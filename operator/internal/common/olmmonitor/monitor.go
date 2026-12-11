package olmmonitor

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/retry"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

// DefaultCheckInterval is how often the background monitor re-checks OLMv0 role aggregation
// and cluster-wide SecuredCluster multiplicity.
const DefaultCheckInterval = 5 * time.Minute

var (
	unsafeOLMRBACDetected = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "rox_operator_unsafe_olm_rbac_detected",
			Help: "Indicates (1) whether OLMv0 role aggregation labels are active on ClusterRoles granting write access to RHACS custom resources, or (0) when remediated/absent.",
		},
		[]string{"resource"},
	)
	taintedCRs = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "rox_operator_tainted_crs",
			Help: "Number of RHACS custom resources currently tainted due to unsafe OLMv0 role aggregation.",
		},
		[]string{"resource"},
	)
	multipleSecuredClustersDetected = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "rox_operator_multiple_secured_clusters_detected",
			Help: "Indicates (1) whether more than one SecuredCluster resource exists in the cluster, or (0) otherwise.",
		},
	)
)

func init() {
	metrics.Registry.MustRegister(unsafeOLMRBACDetected, taintedCRs, multipleSecuredClustersDetected)
}

// Monitor periodically checks OLMv0 role-aggregation exposure, tainted CR counts, and
// duplicate SecuredCluster resources, exposing Prometheus gauges, Warning events, and
// non-fatal status conditions on existing CRs.
type Monitor struct {
	client      ctrlClient.Client
	direct      ctrlClient.Reader
	recorder    events.EventRecorder
	logger      logr.Logger
	interval    time.Duration
	prevUnsafe  map[string]bool
	prevMultiSC bool
}

// NewMonitor creates a new leader-elected OLM security monitor runnable.
func NewMonitor(client ctrlClient.Client, direct ctrlClient.Reader, recorder events.EventRecorder, logger logr.Logger, interval time.Duration) *Monitor {
	if interval <= 0 {
		interval = DefaultCheckInterval
	}
	return &Monitor{
		client:     client,
		direct:     direct,
		recorder:   recorder,
		logger:     logger,
		interval:   interval,
		prevUnsafe: make(map[string]bool),
	}
}

// NeedLeaderElection ensures only the active leader emits Kubernetes events and status updates.
func (m *Monitor) NeedLeaderElection() bool { return true }

// Start implements sigs.k8s.io/controller-runtime/pkg/manager.Runnable.
func (m *Monitor) Start(ctx context.Context) error {
	m.CheckOnce(ctx)
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			m.CheckOnce(ctx)
		}
	}
}

// CheckOnce runs a single detection and reporting pass.
func (m *Monitor) CheckOnce(ctx context.Context) {
	report, reportErr := common.DetectUnsafeOLMRoleAggregation(ctx, m.direct)
	if reportErr != nil {
		m.logger.Error(reportErr, "Failed to check OLMv0 role aggregation status")
	}

	scList := &platform.SecuredClusterList{}
	scErr := m.client.List(ctx, scList)
	if scErr != nil {
		m.logger.Error(scErr, "Failed to list SecuredCluster resources")
	}

	centralList := &platform.CentralList{}
	centralErr := m.client.List(ctx, centralList)
	if centralErr != nil {
		m.logger.Error(centralErr, "Failed to list Central resources")
	}

	reconcileResource[platform.SecuredCluster, *platform.SecuredCluster](
		ctx, m, common.ResourceSecuredClusters, report[common.ResourceSecuredClusters], reportErr == nil, scList.Items, scErr == nil,
	)
	reconcileResource[platform.Central, *platform.Central](
		ctx, m, common.ResourceCentrals, report[common.ResourceCentrals], reportErr == nil, centralList.Items, centralErr == nil,
	)

	if scErr == nil {
		multi := len(scList.Items) > 1
		if multi {
			multipleSecuredClustersDetected.Set(1)
			if !m.prevMultiSC {
				names := make([]string, len(scList.Items))
				for i := range scList.Items {
					names[i] = fmt.Sprintf("%s/%s", scList.Items[i].Namespace, scList.Items[i].Name)
				}
				slices.Sort(names)
				msg := fmt.Sprintf("Multiple SecuredCluster resources detected in cluster: %s", strings.Join(names, ", "))
				m.logger.Info("WARNING: "+msg, "count", len(scList.Items))
				if m.recorder != nil {
					for i := range scList.Items {
						m.recorder.Eventf(&scList.Items[i], nil, corev1.EventTypeWarning, string(platform.ReasonMultipleSecuredClustersNotAllowed), "Monitor", "%s", msg)
					}
				}
			}
		} else {
			multipleSecuredClustersDetected.Set(0)
		}
		m.prevMultiSC = multi
	}
}

type statusObjectPtr[T any] interface {
	*T
	platform.ObjectForStatusController
}

func reconcileResource[T any, PT statusObjectPtr[T]](
	ctx context.Context,
	m *Monitor,
	resource string,
	offending []string,
	reportOK bool,
	items []T,
	listOK bool,
) {
	if listOK {
		tainted := 0
		for i := range items {
			if cond := PT(&items[i]).GetCondition(platform.ConditionTainted); cond != nil && cond.Status == platform.StatusTrue {
				tainted++
			}
		}
		taintedCRs.WithLabelValues(resource).Set(float64(tainted))
	}

	if !reportOK {
		return
	}

	unsafe := len(offending) > 0
	if unsafe {
		unsafeOLMRBACDetected.WithLabelValues(resource).Set(1)
	} else {
		unsafeOLMRBACDetected.WithLabelValues(resource).Set(0)
		m.prevUnsafe[resource] = false
	}

	var msg string
	if unsafe {
		msg = fmt.Sprintf(
			"OLMv0 role aggregation is active for %s.%s (ClusterRole(s): %s). "+
				"Disable role aggregation via OLMConfig.spec.features.roleAggregation.disable: true (CVE-2026-133354).",
			resource, platform.GroupVersion.Group, strings.Join(offending, ", "),
		)
		if !m.prevUnsafe[resource] {
			m.logger.Info("WARNING: "+msg, "resource", resource, "offendingClusterRoles", offending)
		}
	}

	if !listOK {
		return
	}

	emitEvent := unsafe && !m.prevUnsafe[resource]
	m.prevUnsafe[resource] = unsafe

	for i := range items {
		obj := PT(&items[i])
		if emitEvent && m.recorder != nil {
			m.recorder.Eventf(obj, nil, corev1.EventTypeWarning, string(platform.ReasonUnsafeOLMRoleAggregationDetected), "Monitor", "%s", msg)
		}
		m.syncUnsafeCondition(ctx, obj, unsafe, msg)
	}
}

func (m *Monitor) syncUnsafeCondition(ctx context.Context, obj platform.ObjectForStatusController, unsafe bool, unsafeMsg string) {
	if obj.GetDeletionTimestamp() != nil {
		return
	}

	existing := obj.GetCondition(platform.ConditionUnsafeOLMRoleAggregation)
	if !unsafe && (existing == nil || existing.Status == platform.StatusFalse) {
		return
	}

	desired := platform.StackRoxCondition{
		Type:               platform.ConditionUnsafeOLMRoleAggregation,
		Status:             platform.StatusFalse,
		Reason:             platform.ReasonOLMRoleAggregationDisabled,
		Message:            "OLMv0 role aggregation is not active for this resource",
		LastTransitionTime: metav1.Now(),
	}
	if unsafe {
		desired.Status = platform.StatusTrue
		desired.Reason = platform.ReasonUnsafeOLMRoleAggregationDetected
		desired.Message = unsafeMsg
	}

	if existing != nil && existing.Status == desired.Status && existing.Reason == desired.Reason && existing.Message == desired.Message {
		return
	}

	key := ctrlClient.ObjectKeyFromObject(obj)
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		fresh := obj.DeepCopyObject().(platform.ObjectForStatusController)
		if err := m.client.Get(ctx, key, fresh); err != nil {
			return err
		}
		if !fresh.SetCondition(desired) {
			return nil
		}
		return m.client.Status().Update(ctx, fresh)
	})
	if ctrlClient.IgnoreNotFound(err) != nil {
		m.logger.Error(err, "Failed to update UnsafeOLMRoleAggregation status condition",
			"namespace", obj.GetNamespace(), "name", obj.GetName())
	}
}
