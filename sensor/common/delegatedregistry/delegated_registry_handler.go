package delegatedregistry

import (
	"context"
	"errors"
	"time"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/internalapi/central"
	"github.com/stackrox/rox/pkg/centralsensor"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/sensor/common"
	detectormetrics "github.com/stackrox/rox/sensor/common/detector/metrics"
	"github.com/stackrox/rox/sensor/common/message"
	"github.com/stackrox/rox/sensor/common/registry"
	"github.com/stackrox/rox/sensor/common/scan"
	"github.com/stackrox/rox/sensor/common/trace"
	"google.golang.org/grpc"
)

var (
	log = logging.LoggerForModule()

	scanTimeout         = env.ScanTimeout.DurationSetting()
	statusUpdateTimeout = 10 * time.Second

	enabled = env.LocalImageScanningEnabled.BooleanSetting() && !env.DelegatedScanningDisabled.BooleanSetting()
)

// Handler is responsible for processing delegated registry related requests
// from Central.
type Handler interface {
	common.SensorComponent
}

type clusterIDPeeker interface {
	GetNoWait() string
}

type delegatedRegistryImpl struct {
	registryStore *registry.Store
	// deploymentReprocessor, if not nil, is invoked after an effective delegated registry
	// config change so that Sensor re-resolves all deployments and publishes updated
	// IsClusterLocal metadata. Without it, only deployments that change for other reasons
	// would pick up the new config.
	deploymentReprocessor func()

	stopSig   concurrency.Signal
	localScan *scan.LocalScan
	imageSvc  v1.ImageServiceClient
	clusterID clusterIDPeeker
}

func (d *delegatedRegistryImpl) Name() string {
	return "delegatedregistry.delegatedRegistryImpl"
}

// NewHandler returns a new instance of Handler. The deploymentReprocessor callback, if
// not nil, is invoked after an effective delegated registry config change so that
// deployment metadata derived from the config (IsClusterLocal) is refreshed. It must
// trigger the re-resolution only after the config has been applied, so that the resolver
// observes the new config.
func NewHandler(clusterID clusterIDPeeker, registryStore *registry.Store, localScan *scan.LocalScan, deploymentReprocessor func()) Handler {
	return &delegatedRegistryImpl{
		registryStore:         registryStore,
		deploymentReprocessor: deploymentReprocessor,
		stopSig:               concurrency.NewSignal(),
		localScan:             localScan,
		clusterID:             clusterID,
	}
}

func (d *delegatedRegistryImpl) Capabilities() []centralsensor.SensorCapability {
	if !enabled {
		return nil
	}

	return []centralsensor.SensorCapability{centralsensor.DelegatedRegistryCap}
}

func (d *delegatedRegistryImpl) Notify(_ common.SensorComponentEvent) {}

func (d *delegatedRegistryImpl) Accepts(msg *central.MsgToSensor) bool {
	if !enabled {
		return false
	}
	return msg.GetDelegatedRegistryConfig() != nil || msg.GetScanImage() != nil || msg.GetImageIntegrations() != nil
}

func (d *delegatedRegistryImpl) ProcessMessage(_ context.Context, msg *central.MsgToSensor) error {
	if !enabled {
		return nil
	}

	switch {
	case msg.GetDelegatedRegistryConfig() != nil:
		return d.processUpdatedDelegatedRegistryConfig(msg.GetDelegatedRegistryConfig())
	case msg.GetScanImage() != nil:
		return d.processScanImage(msg.GetScanImage())
	case msg.GetImageIntegrations() != nil:
		return d.processImageIntegrations(msg.GetImageIntegrations())
	}

	return nil
}

func (d *delegatedRegistryImpl) ResponsesC() <-chan *message.ExpiringMessage {
	return nil
}

func (d *delegatedRegistryImpl) Start() error {
	return nil
}

func (d *delegatedRegistryImpl) Stop() {
	d.stopSig.Signal()
}

func (d *delegatedRegistryImpl) processUpdatedDelegatedRegistryConfig(config *central.DelegatedRegistryConfig) error {
	select {
	case <-d.stopSig.Done():
		return errors.New("could not process updated delegated registry config, stop requested")
	default:
		configChanged := d.registryStore.SetDelegatedRegistryConfig(config)
		detectormetrics.UpdateScannerConfigurationInfo(config)
		log.Infof("Upserted delegated registry config: %q", config)
		if configChanged && d.deploymentReprocessor != nil {
			// The store swap above completed before this callback runs, so the resolver
			// observes the new config whenever it processes the requested pass. The
			// publish may block while the resolver's queue is saturated, which only
			// delays this component's remaining messages until the backlog drains.
			d.deploymentReprocessor()
		}
	}
	return nil
}

func (d *delegatedRegistryImpl) processScanImage(scanReq *central.ScanImage) error {
	select {
	case <-d.stopSig.Done():
		return errors.New("could not process scan image request, stop requested")
	default:
		log.Infof("Received scan request: %q", scanReq)

		// Spawn a goroutine so that this handler doesn't block other messages from being processed
		// while waiting for scan to complete.
		go d.executeScan(scanReq)
	}

	return nil
}

func (d *delegatedRegistryImpl) executeScan(scanReq *central.ScanImage) {
	ci, err := utils.GenerateImageFromString(scanReq.GetImageName())
	if err != nil {
		d.sendScanStatusUpdate(scanReq, err)
		return
	}

	ctx, cancel := context.WithTimeout(trace.Background(d.clusterID), scanTimeout)
	defer cancel()

	// Execute the scan, ignore returned image because will be sent to Central during enrichment.
	_, err = d.localScan.EnrichLocalImageInNamespace(ctx, d.imageSvc, &scan.LocalScanRequest{
		ID:        scanReq.GetRequestId(),
		Image:     ci,
		Namespace: scanReq.GetNamespace(),
		Force:     scanReq.GetForce(),
	})
	if err != nil {
		log.Errorf("Scan failed for req %q image %q: %v", scanReq.GetRequestId(), ci.GetName().GetFullName(), err)

		if errors.Is(err, scan.ErrEnrichNotStarted) {
			// This error indicates enrichment never started and therefore a message will
			// not be sent to Central for this request.

			// Send an update now to be a good citizen so that the waiting goroutine in
			// Central is not waiting for the full timeout and the failure reason is
			// communicated.
			d.sendScanStatusUpdate(scanReq, err)
		}
	}
}

func (d *delegatedRegistryImpl) sendScanStatusUpdate(scanReq *central.ScanImage, enrichErr error) {
	ctx, cancel := context.WithTimeout(trace.Background(d.clusterID), statusUpdateTimeout)
	defer cancel()

	req := &v1.UpdateLocalScanStatusInternalRequest{
		RequestId: scanReq.GetRequestId(),
		Error:     enrichErr.Error(),
	}

	_, err := d.imageSvc.UpdateLocalScanStatusInternal(ctx, req)
	if err != nil {
		log.Warnf("Error sending local scan status update for req %q image %q: %v", scanReq.GetRequestId(), scanReq.GetImageName(), err)
	}
}

func (d *delegatedRegistryImpl) SetCentralGRPCClient(cc grpc.ClientConnInterface) {
	d.imageSvc = v1.NewImageServiceClient(cc)
	log.Debug("Received central GRPC client connection")
}

func (d *delegatedRegistryImpl) processImageIntegrations(iiReq *central.ImageIntegrations) error {
	select {
	case <-d.stopSig.Done():
		return errors.New("could not process updated image integrations, stop requested")
	default:
		log.Infof("Received %d updated (refresh: %t) and %d deleted image integrations", len(iiReq.GetUpdatedIntegrations()), iiReq.GetRefresh(), len(iiReq.GetDeletedIntegrationIds()))

		d.registryStore.UpsertCentralRegistryIntegrations(iiReq.GetUpdatedIntegrations(), iiReq.GetRefresh())
		d.registryStore.DeleteCentralRegistryIntegrations(iiReq.GetDeletedIntegrationIds())
	}
	return nil
}
