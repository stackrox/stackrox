package datastore

// Regression test for the ABBA deadlock between UpdateCluster and replaceConnection (ROX-40410).
//
// Lock ordering before the fix:
//   UpdateCluster:     ds.lock.Lock() → cm.GetConnection() → connectionsByClusterIDMutex.RLock()
//   replaceConnection: connectionsByClusterIDMutex.Lock() → UpdateSensorDeploymentIdentification() → ds.lock.Lock()
//
// Fix: call cm.GetConnection() outside ds.lock.

import (
	"context"
	"testing"
	"time"

	roxsync "github.com/stackrox/rox/pkg/sync"

	clusterStoreMocks "github.com/stackrox/rox/central/cluster/store/cluster/mocks"
	connection "github.com/stackrox/rox/central/sensor/service/connection"
	connectionMocks "github.com/stackrox/rox/central/sensor/service/connection/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/fixtures/fixtureconsts"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/simplecache"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestUpdateCluster_NoDeadlockWithConcurrentReplaceConnection(t *testing.T) {
	ctrl := gomock.NewController(t)

	clusterStore := clusterStoreMocks.NewMockStore(ctrl)
	cm := connectionMocks.NewMockManager(ctrl)

	ds := &datastoreImpl{
		clusterStorage:           clusterStore,
		cm:                       cm,
		idToNameCache:            simplecache.New(),
		idToNamespaceFilterCache: simplecache.New(),
		nameToIDCache:            simplecache.New(),
	}

	ctx := sac.WithAllAccess(context.Background())
	clusterID := fixtureconsts.Cluster1

	cluster := &storage.Cluster{
		Id:        clusterID,
		Name:      "test-cluster",
		MainImage: "docker.io/stackrox/rox:latest",
	}

	// Both UpdateCluster and UpdateSensorDeploymentIdentification hit storage.
	clusterStore.EXPECT().Get(gomock.Any(), clusterID).Return(cluster, true, nil).AnyTimes()
	clusterStore.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	// fakeMu simulates connectionsByClusterIDMutex inside replaceConnection.
	// Use stdlib sync to avoid the pkg/sync watchdog interfering with the test timeout.
	var fakeMu roxsync.RWMutex

	// Channels to orchestrate the ABBA scenario deterministically.
	getConnCalled := make(chan struct{}) // goroutine A signals: GetConnection called (ds.lock state depends on fix)
	writeLocked := make(chan struct{})   // goroutine B signals: fakeMu write lock is held

	cm.EXPECT().GetConnection(clusterID).DoAndReturn(func(_ string) connection.SensorConnection {
		// Without the fix, ds.lock is held here. With the fix, it has already been released.
		close(getConnCalled)
		<-writeLocked
		// Try RLock — blocked before the fix (goroutine B holds write lock AND waits for ds.lock).
		// Succeeds after the fix (goroutine B acquires ds.lock and releases fakeMu quickly).
		fakeMu.RLock()
		defer fakeMu.RUnlock()
		return nil
	})

	identification := &storage.SensorDeploymentIdentification{}

	// Goroutine B simulates replaceConnection: holds connectionsByClusterIDMutex then calls
	// UpdateSensorDeploymentIdentification (which needs ds.lock).
	go func() {
		<-getConnCalled
		fakeMu.Lock()
		close(writeLocked)
		// Before the fix: deadlocks here (ds.lock held by goroutine A).
		// After the fix: succeeds (ds.lock already released by UpdateCluster before GetConnection).
		_ = ds.UpdateSensorDeploymentIdentification(ctx, clusterID, identification)
		fakeMu.Unlock()
	}()

	done := make(chan error, 1)
	go func() {
		done <- ds.UpdateCluster(ctx, cluster)
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: UpdateCluster and UpdateSensorDeploymentIdentification are stuck; regression of ROX-40410")
	}
}
