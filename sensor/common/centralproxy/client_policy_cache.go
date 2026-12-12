package centralproxy

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/go-logr/logr"
	"github.com/stackrox/rox/pkg/pods"
	"github.com/stackrox/rox/pkg/sync"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
)

type clientPolicySnapshot struct {
	document *clientPolicyDocument
	caRoots  map[clientPolicyCARef]*clientCAWatch
}

// attemptWatchStop scopes the policy document watches of one initialization
// attempt. Close stops that attempt's watches without stopping the
// ClientPolicy, so a retry can launch fresh watches; when the policy stops at
// Sensor teardown, Close is called on the attempt's behalf, releasing a
// successful attempt's watches together with the policy.
type attemptWatchStop struct {
	stop   chan struct{}
	closed sync.Once
}

func newAttemptWatchStop(policyStop <-chan struct{}) *attemptWatchStop {
	watchStop := &attemptWatchStop{stop: make(chan struct{})}
	go func() {
		select {
		case <-policyStop:
		case <-watchStop.stop:
		}
		watchStop.Close()
	}()
	return watchStop
}

// Done exposes the stop channel the attempt's watches run under.
func (w *attemptWatchStop) Done() <-chan struct{} {
	return w.stop
}

// Close stops the attempt's watches at most once.
func (w *attemptWatchStop) Close() {
	w.closed.Do(func() { close(w.stop) })
}

type clientCAWatch struct {
	roots atomic.Pointer[x509.CertPool]
	stop  chan struct{}
}

func (p *ClientPolicy) configMapInformer(namespace, name string) cache.SharedIndexInformer {
	factory := informers.NewSharedInformerFactoryWithOptions(p.client, 0,
		informers.WithNamespace(namespace),
		informers.WithTweakListOptions(func(options *metav1.ListOptions) {
			options.FieldSelector = fields.OneTermEqualSelector("metadata.name", name).String()
		}))
	return factory.Core().V1().ConfigMaps().Informer()
}

// startPolicyWatch starts the document watches for one initialization attempt;
// the handlers it registers are gated on stop, the attempt's channel, so a
// retired attempt cannot write the document state of a later one.
func (p *ClientPolicy) startPolicyWatch(ctx context.Context, stop <-chan struct{}) error {
	var synced []cache.InformerSynced
	for _, name := range []string{ClientPolicyConfigMapName, ClientPolicyDefaultsConfigMapName} {
		informer := p.configMapInformer(pods.GetPodNamespace(), name)
		registration, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
			AddFunc:    func(obj any) { p.updatePolicy(obj, name, false, stop) },
			UpdateFunc: func(_, obj any) { p.updatePolicy(obj, name, false, stop) },
			DeleteFunc: func(obj any) { p.updatePolicy(obj, name, true, stop) },
		})
		if err != nil {
			return fmt.Errorf("watching client policy: %w", err)
		}
		go informer.Run(stop)
		synced = append(synced, informer.HasSynced, registration.HasSynced)
	}
	if !cache.WaitForCacheSync(ctx.Done(), synced...) {
		return fmt.Errorf("waiting for client policy watch: %w", ctx.Err())
	}
	p.watchMu.Lock()
	defer p.watchMu.Unlock()
	// Stop holds watchMu while it releases the state, so by the time this
	// critical section runs, a closed stop channel means Stop completed:
	// publishing after it would resurrect the policy and leave replacement CA
	// watches running with no teardown left to stop them. Failing the attempt
	// lets the retry loop observe Stop without republishing.
	select {
	case <-p.stop:
		return errors.New("client policy stopped during initialization")
	default:
	}
	p.publishPolicy()
	if p.policy.Load() == nil {
		return errors.New("client policy is missing or invalid after watch synchronization")
	}
	// Readiness commits with the publication, under the lock Stop holds, so an
	// attempt cannot report a stopped policy as ready.
	p.ready.Store(true)
	// CA watch synchronization is deliberately not awaited: the Sensor service
	// account cannot watch every referenced CA ConfigMap, for example the
	// metrics CA on clusters without the monitoring RBAC, and an unavailable CA
	// must not block startup of unrelated clients. Requests verified by an
	// unsynced CA fail closed in verifyClientCertificate.
	return nil
}

// resetDocumentsForAttempt scopes the watched document state to a fresh
// attempt: documents observed by earlier attempts are dropped. The attempt's
// informers reconcile against the current API state, and entries carried over
// from a failed attempt can never be re-observed from there — an invalid
// document whose ConfigMap was since deleted would fail every retry, and a
// valid document that outlived its ConfigMap would keep authorizing deleted
// clients once the proxy comes up.
func (p *ClientPolicy) resetDocumentsForAttempt() {
	p.watchMu.Lock()
	defer p.watchMu.Unlock()
	p.documents = make(map[string]*clientPolicyDocument)
}

func (p *ClientPolicy) updatePolicy(obj any, name string, deleted bool, attemptStop <-chan struct{}) {
	cm := watchedConfigMap(obj, pods.GetPodNamespace(), name)
	if cm == nil {
		return
	}
	p.watchMu.Lock()
	defer p.watchMu.Unlock()
	select {
	case <-p.stop:
		return
	case <-attemptStop:
		// The attempt that registered this handler was retired; its late
		// events must not write the newer attempt's document state.
		return
	default:
	}
	if deleted {
		delete(p.documents, name)
	} else {
		document, err := parseClientPolicy(cm)
		if err != nil {
			log.Warnf("Invalid Sensor proxy client policy %s: %v", name, err)
		}
		p.documents[name] = document
	}
	p.publishPolicy()
}

// publishPolicy combines both documents while watchMu is held, custom entries
// before installation defaults so that custom entries shadow them at match
// time. A present but invalid document invalidates the union; an absent
// document contributes no clients.
func (p *ClientPolicy) publishPolicy() {
	document := &clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{}}
	for _, name := range []string{ClientPolicyConfigMapName, ClientPolicyDefaultsConfigMapName} {
		doc, present := p.documents[name]
		if !present {
			continue
		}
		if doc == nil {
			p.policy.Store(nil)
			return
		}
		document.Clients = append(document.Clients, doc.Clients...)
	}
	if err := validateClientPolicyUnion(document); err != nil {
		log.Warnf("Invalid combined Sensor proxy client policy: %v", err)
		p.policy.Store(nil)
		return
	}
	watching := p.reconcileCAWatches(document)
	p.policy.Store(&clientPolicySnapshot{document: document, caRoots: watching})
}

func clientPolicyCARefs(document *clientPolicyDocument) map[clientPolicyCARef]struct{} {
	refs := make(map[clientPolicyCARef]struct{})
	for _, entry := range document.Clients {
		if entry.AuthType == clientAuthMTLS {
			refs[entry.caRef] = struct{}{}
		}
	}
	return refs
}

func (p *ClientPolicy) reconcileCAWatches(document *clientPolicyDocument) map[clientPolicyCARef]*clientCAWatch {
	watching := make(map[clientPolicyCARef]*clientCAWatch)
	for ref := range clientPolicyCARefs(document) {
		if existing := p.caWatches[ref]; existing != nil {
			watching[ref] = existing
			continue
		}
		watch, err := p.startCAWatch(ref)
		if err != nil {
			log.Warnf("Cannot watch client CA ConfigMap: %v", err)
			continue
		}
		watching[ref] = watch
	}
	for ref, watch := range p.caWatches {
		if watching[ref] == nil {
			close(watch.stop)
		}
	}
	p.caWatches = watching
	return watching
}

func (p *ClientPolicy) startCAWatch(ref clientPolicyCARef) (*clientCAWatch, error) {
	watch := &clientCAWatch{stop: make(chan struct{})}
	informer := p.configMapInformer(ref.Namespace, ref.ConfigMap)
	// API errors can contain the expanded namespace or ConfigMap name.
	if err := informer.SetWatchErrorHandler(func(_ *cache.Reflector, _ error) {
		log.Warn("Sensor proxy client CA watch failed")
	}); err != nil {
		return nil, errors.New("configuring client CA watch error handler")
	}
	_, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj any) { watch.update(obj, ref) },
		UpdateFunc: func(_, obj any) { watch.update(obj, ref) },
		DeleteFunc: func(obj any) {
			if watchedConfigMap(obj, ref.Namespace, ref.ConfigMap) != nil {
				watch.roots.Store(nil)
			}
		},
	})
	if err != nil {
		return nil, fmt.Errorf("watching client CA: %w", err)
	}
	// Reflector stream errors bypass the watch error handler and can expose expanded values.
	ctx := klog.NewContext(wait.ContextForChannel(watch.stop), logr.Discard())
	go informer.RunWithContext(ctx)
	return watch, nil
}

func watchedConfigMap(obj any, namespace, name string) *corev1.ConfigMap {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	cm, ok := obj.(*corev1.ConfigMap)
	if !ok || cm.Namespace != namespace || cm.Name != name {
		return nil
	}
	return cm
}

func (w *clientCAWatch) update(obj any, ref clientPolicyCARef) {
	cm := watchedConfigMap(obj, ref.Namespace, ref.ConfigMap)
	if cm == nil {
		return
	}
	roots, err := parseClientCARoots([]byte(cm.Data[ref.Key]))
	if err != nil {
		w.roots.Store(nil)
		return
	}
	w.roots.Store(roots)
}

// releaseAttemptWatches drops the snapshot and the CA watches an attempt
// started before its synchronization failed. Every open CA watch belonged to
// that attempt — its publications replaced earlier ones — and would otherwise
// keep polling the API with no later attempt guaranteed to replace or stop
// them; the interim snapshot must not outlive the attempt either.
func (p *ClientPolicy) releaseAttemptWatches() {
	p.watchMu.Lock()
	defer p.watchMu.Unlock()
	for _, watch := range p.caWatches {
		close(watch.stop)
	}
	p.caWatches = nil
	p.policy.Store(nil)
}

// Stop releases all policy and CA watches.
func (p *ClientPolicy) Stop() {
	if p == nil {
		return
	}
	p.stopOnce.Do(func() {
		p.watchMu.Lock()
		defer p.watchMu.Unlock()
		close(p.stop)
		for _, watch := range p.caWatches {
			close(watch.stop)
		}
		p.caWatches = nil
		p.policy.Store(nil)
		p.ready.Store(false)
	})
}
