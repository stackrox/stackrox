package datastore

import (
	"context"
	"errors"
	"testing"

	storeMocks "github.com/stackrox/rox/central/alert/datastore/internal/store/mocks"
	platformMatcherMocks "github.com/stackrox/rox/central/platform/matcher/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func makeScopedAlert(id, clusterID, namespace string) *storage.Alert {
	return &storage.Alert{
		Id:        id,
		ClusterId: clusterID,
		Namespace: namespace,
		Entity: &storage.Alert_Deployment_{
			Deployment: &storage.Alert_Deployment{
				Id:        "dep-" + id,
				ClusterId: clusterID,
				Namespace: namespace,
			},
		},
		State: storage.ViolationState_ACTIVE,
	}
}

func TestUpsertAlert(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockStore := storeMocks.NewMockStore(ctrl)
	mockMatcher := platformMatcherMocks.NewMockPlatformMatcher(ctrl)
	ds := New(nil, mockStore, mockMatcher)

	alert := makeScopedAlert("a1", "c1", "ns1")

	// Denied by SAC.
	err := ds.UpsertAlert(sac.WithNoAccess(context.Background()), alert)
	require.ErrorIs(t, err, sac.ErrResourceAccessDenied)

	// Allowed by SAC.
	ctx := sac.WithAllAccess(context.Background())
	mockMatcher.EXPECT().MatchAlert(alert).Return(false, nil)
	mockStore.EXPECT().UpsertMany(ctx, []*storage.Alert{alert}).Return(nil)
	require.NoError(t, ds.UpsertAlert(ctx, alert))
}

func TestUpsertAlerts(t *testing.T) {
	t.Run("empty batch is a no-op", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := storeMocks.NewMockStore(ctrl)
		mockMatcher := platformMatcherMocks.NewMockPlatformMatcher(ctrl)
		ds := New(nil, mockStore, mockMatcher)

		require.NoError(t, ds.UpsertAlerts(sac.WithAllAccess(context.Background()), nil))
	})

	t.Run("new and existing alerts with duplicate IDs deduplicated last-write-wins", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := storeMocks.NewMockStore(ctrl)
		mockMatcher := platformMatcherMocks.NewMockPlatformMatcher(ctrl)
		ds := New(nil, mockStore, mockMatcher)
		ctx := sac.WithAllAccess(context.Background())

		a1First := makeScopedAlert("a1", "c1", "ns1")
		a1Second := makeScopedAlert("a1", "c1", "ns1")
		a1Second.State = storage.ViolationState_RESOLVED
		a2New := makeScopedAlert("a2", "c1", "ns1")
		a1Old := makeScopedAlert("a1", "c1", "ns1")

		mockStore.EXPECT().GetMany(ctx, []string{"a1", "a2"}).Return([]*storage.Alert{a1Old}, []int{1}, nil)
		mockMatcher.EXPECT().MatchAlert(a1Second).Return(false, nil)
		mockMatcher.EXPECT().MatchAlert(a2New).Return(false, nil)
		mockStore.EXPECT().UpsertMany(ctx, []*storage.Alert{a1Second, a2New}).Return(nil)

		require.NoError(t, ds.UpsertAlerts(ctx, []*storage.Alert{a1First, a2New, a1Second}))
	})

	t.Run("existing alert denied by SAC", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := storeMocks.NewMockStore(ctrl)
		mockMatcher := platformMatcherMocks.NewMockPlatformMatcher(ctrl)
		ds := New(nil, mockStore, mockMatcher)
		ctx := sac.WithNoAccess(context.Background())

		a1 := makeScopedAlert("a1", "c1", "ns1")
		mockStore.EXPECT().GetMany(ctx, []string{"a1"}).Return([]*storage.Alert{a1.CloneVT()}, nil, nil)

		err := ds.UpsertAlerts(ctx, []*storage.Alert{a1})
		require.ErrorContains(t, err, sac.ErrResourceAccessDenied.Error())
	})

	t.Run("existing alert scope change rejected while valid alerts still upserted", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := storeMocks.NewMockStore(ctrl)
		mockMatcher := platformMatcherMocks.NewMockPlatformMatcher(ctrl)
		ds := New(nil, mockStore, mockMatcher)
		ctx := sac.WithAllAccess(context.Background())

		a1Bad := makeScopedAlert("a1", "c1", "ns2")
		a1Old := makeScopedAlert("a1", "c1", "ns1")
		a2Good := makeScopedAlert("a2", "c1", "ns1")

		mockStore.EXPECT().GetMany(ctx, []string{"a1", "a2"}).Return([]*storage.Alert{a1Old}, []int{1}, nil)
		mockMatcher.EXPECT().MatchAlert(a2Good).Return(false, nil)
		mockStore.EXPECT().UpsertMany(ctx, []*storage.Alert{a2Good}).Return(nil)

		err := ds.UpsertAlerts(ctx, []*storage.Alert{a1Bad, a2Good})
		require.ErrorContains(t, err, "cannot change the cluster or namespace")
	})

	t.Run("GetMany error returns immediately", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := storeMocks.NewMockStore(ctrl)
		mockMatcher := platformMatcherMocks.NewMockPlatformMatcher(ctrl)
		ds := New(nil, mockStore, mockMatcher)
		ctx := sac.WithAllAccess(context.Background())

		a1 := makeScopedAlert("a1", "c1", "ns1")
		mockStore.EXPECT().GetMany(ctx, []string{"a1"}).Return(nil, nil, errors.New("db down"))

		err := ds.UpsertAlerts(ctx, []*storage.Alert{a1})
		require.ErrorContains(t, err, "db down")
	})

	t.Run("UpsertMany error is returned", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := storeMocks.NewMockStore(ctrl)
		mockMatcher := platformMatcherMocks.NewMockPlatformMatcher(ctrl)
		ds := New(nil, mockStore, mockMatcher)
		ctx := sac.WithAllAccess(context.Background())

		a1 := makeScopedAlert("a1", "c1", "ns1")
		mockStore.EXPECT().GetMany(ctx, []string{"a1"}).Return(nil, []int{0}, nil)
		mockMatcher.EXPECT().MatchAlert(a1).Return(false, nil)
		mockStore.EXPECT().UpsertMany(ctx, []*storage.Alert{a1}).Return(errors.New("write failed"))

		err := ds.UpsertAlerts(ctx, []*storage.Alert{a1})
		require.ErrorContains(t, err, "write failed")
	})
}
