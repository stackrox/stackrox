package centralproxy

import (
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-logr/logr/funcr"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	clientfeatures "k8s.io/client-go/features"
	clientfeaturestesting "k8s.io/client-go/features/testing"
	"k8s.io/client-go/kubernetes/fake"
	k8sTesting "k8s.io/client-go/testing"
	"k8s.io/klog/v2"
)

func TestClientCAWatchDoesNotLogStreamErrors(t *testing.T) {
	clientfeaturestesting.SetFeatureDuringTest(t, clientfeatures.WatchListClient, false)
	state := klog.CaptureState()
	t.Cleanup(state.Restore)

	for name, sanitized := range map[string]bool{
		"default informer exposes stream error": false,
		"CA informer suppresses stream error":   true,
	} {
		t.Run(name, func(t *testing.T) {
			var logs strings.Builder
			var mu sync.Mutex
			klog.SetLogger(funcr.New(func(_, message string) {
				mu.Lock()
				defer mu.Unlock()
				logs.WriteString(message)
			}, funcr.Options{}))

			const expandedValue = "expanded-private-ca-namespace"
			synctest.Test(t, func(t *testing.T) {
				client := fake.NewClientset()
				streams := make(chan *watch.RaceFreeFakeWatcher, 1)
				client.PrependWatchReactor("configmaps", func(k8sTesting.Action) (bool, watch.Interface, error) {
					stream := watch.NewRaceFreeFake()
					streams <- stream
					return true, stream, nil
				})
				policy := NewClientPolicy(client)
				ref := clientPolicyCARef{Namespace: expandedValue, ConfigMap: "client-ca", Key: "ca.crt"}
				if sanitized {
					caWatch, err := policy.startCAWatch(ref)
					require.NoError(t, err)
					defer close(caWatch.stop)
				} else {
					stop := make(chan struct{})
					defer close(stop)
					go policy.configMapInformer(ref.Namespace, ref.ConfigMap).Run(stop)
				}

				select {
				case stream := <-streams:
					stream.Error(&metav1.Status{
						Status: metav1.StatusFailure, Reason: metav1.StatusReasonForbidden,
						Code: http.StatusForbidden, Message: "cannot watch namespace " + expandedValue,
					})
				case <-time.After(time.Minute):
					t.Fatal("CA watch did not start")
				}
				// Reconnection confirms the reflector finished handling and logging the error.
				select {
				case <-streams:
				case <-time.After(time.Minute):
					t.Fatal("CA watch did not reconnect after the stream error")
				}
			})

			mu.Lock()
			defer mu.Unlock()
			if sanitized {
				assert.NotContains(t, logs.String(), expandedValue)
			} else {
				assert.Contains(t, logs.String(), expandedValue)
			}
		})
	}
}
