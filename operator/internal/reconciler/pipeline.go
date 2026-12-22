package reconciler

import (
	"github.com/go-logr/logr"
	"github.com/operator-framework/helm-operator-plugins/pkg/client"
	"github.com/operator-framework/helm-operator-plugins/pkg/extensions"
	"github.com/operator-framework/helm-operator-plugins/pkg/reconciler"
	"github.com/operator-framework/helm-operator-plugins/pkg/values"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/image"
	"github.com/stackrox/rox/operator/internal/common/confighash"
	commonLabels "github.com/stackrox/rox/operator/internal/common/labels"
	"github.com/stackrox/rox/operator/internal/common/rendercache"
	"github.com/stackrox/rox/operator/internal/overlays"
	"github.com/stackrox/rox/operator/internal/tlsprofile"
	"github.com/stackrox/rox/pkg/helm/charts"
	"github.com/stackrox/rox/pkg/images/defaults"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/kube"
	"helm.sh/helm/v3/pkg/postrender"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

// Pipeline defines how a CR is turned into Kubernetes objects: the pre-extensions, the values translator, the chart,
// the Go-rendered resources and the post-renderers. Everything that determines the rendered objects is part of the
// pipeline; only how Helm talks to the cluster differs between users (see HelmEnv).
//
// A Pipeline is used both by the reconciler registered with the controller manager (SetupReconcilerWithManager)
// and by offline rendering in tests (operator/internal/render), so that tests exercise the production rendering
// flow.
type Pipeline struct {
	GVK         schema.GroupVersionKind
	ChartPrefix image.ChartPrefix
	// PreExtensions run in the given order, before values translation.
	PreExtensions []extensions.ReconcileExtension
	Translator    values.Translator
	// RenderCache is shared between pre-extensions and post-renderers. May be nil.
	RenderCache *rendercache.RenderCache
	// GoResources are the resources rendered by Go code instead of chart templates, if Go rendering is enabled
	// for a CR (see GoRenderingDisabledAnnotation). May be nil.
	GoResources GoResources
	// PostRenderers run in the given order on the rendered manifests (excluding hooks). The helm-operator fork
	// always appends a post-renderer setting owner references.
	PostRenderers []client.PostRendererProvider
}

// PipelineDeps are the dependencies needed to construct a Pipeline.
type PipelineDeps struct {
	Client        ctrlClient.Client
	APIReader     ctrlClient.Reader
	EventRecorder events.EventRecorder
	Logger        logr.Logger
	// ProxyEnv are the proxy environment variables of the operator.
	ProxyEnv   map[string]string
	TLSProfile *tlsprofile.TLSProfile
}

// LoadChart loads the chart with the given prefix, instantiated for use by the operator.
func LoadChart(chartPrefix image.ChartPrefix, flavor defaults.ImageFlavor) (*chart.Chart, error) {
	metaVals := charts.GetMetaValuesForFlavor(flavor)
	metaVals.Operator = true

	metaVals.ImagePullSecrets.AllowNone = true

	return image.GetDefaultImage().LoadChart(chartPrefix, metaVals)
}

// DefaultPostRenderers returns the post-renderers shared by all pipelines: user-defined overlays, default labels,
// and the config hash pod template annotation.
func DefaultPostRenderers(renderCache *rendercache.RenderCache) []client.PostRendererProvider {
	return []client.PostRendererProvider{
		func(rm meta.RESTMapper, kubeClient kube.Interface, obj ctrlClient.Object) postrender.PostRenderer {
			return overlays.NewOverlayPostRenderer(obj, obj.GetNamespace())
		},
		func(rm meta.RESTMapper, kubeClient kube.Interface, obj ctrlClient.Object) postrender.PostRenderer {
			return commonLabels.NewLabelPostRenderer(kubeClient, commonLabels.DefaultLabels())
		},
		func(rm meta.RESTMapper, kubeClient kube.Interface, obj ctrlClient.Object) postrender.PostRenderer {
			return confighash.NewPodTemplateAnnotationPostRenderer(kubeClient, obj, renderCache)
		},
	}
}

// HelmEnv is how Helm talks to the cluster, which is the only part of the flow that differs between the production
// reconciler and offline rendering.
type HelmEnv struct {
	ActionConfigGetter client.ActionConfigGetter
	// ExtraActionClientGetterOptions are applied after the pipeline's options (e.g., to make installs dry runs).
	ExtraActionClientGetterOptions []client.ActionClientGetterOption
	// WrapActionClientGetter, if set, wraps the Helm action client getter (e.g., to capture releases). It is
	// applied before the pipeline's Go rendering wrapper, i.e., it sees the chart including Go-rendered objects.
	WrapActionClientGetter func(client.ActionClientGetter) client.ActionClientGetter
}

// ReconcilerOptions returns the reconciler options that wire the pipeline, with the given chart, into a reconciler.
func (p Pipeline) ReconcilerOptions(chrt *chart.Chart, env HelmEnv) ([]reconciler.Option, error) {
	getterOpts := []client.ActionClientGetterOption{
		client.AppendPostRenderers(p.PostRenderers...),
		// Disable rollbacks here. Failed installs/upgrades leave the release in a failed state.
		// Recovery happens by correcting the spec so subsequent reconcile attempts succeed.
		// See also https://github.com/operator-framework/helm-operator-plugins/issues/421.
		client.WithFailureRollbacks(false),
	}
	getterOpts = append(getterOpts, env.ExtraActionClientGetterOptions...)
	actionClientGetter, err := client.NewActionClientGetter(env.ActionConfigGetter, getterOpts...)
	if err != nil {
		return nil, errors.Wrap(err, "creating action client getter")
	}
	if env.WrapActionClientGetter != nil {
		actionClientGetter = env.WrapActionClientGetter(actionClientGetter)
	}

	translator := p.Translator
	if p.GoResources != nil {
		goRendering := &goRendering{goResources: p.GoResources, chart: chrt}
		translator = goRendering.translator(translator)
		actionClientGetter = goRendering.actionClientGetter(actionClientGetter)
	}
	opts := []reconciler.Option{
		reconciler.WithChart(*chrt),
		reconciler.WithGroupVersionKind(p.GVK),
		reconciler.WithValueTranslator(translator),
		reconciler.WithActionClientGetter(actionClientGetter),
		reconciler.SkipPrimaryGVKSchemeRegistration(true),
		reconciler.StripManifestFromStatus(true),
	}
	for _, ext := range p.PreExtensions {
		opts = append(opts, reconciler.WithPreExtension(ext))
	}
	return opts, nil
}
