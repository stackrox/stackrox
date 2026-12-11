package datastore

import (
	"testing"

	"github.com/stackrox/rox/central/networkgraph/config/datastore/internal/store/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestInitDefaultConfig(t *testing.T) {
	t.Run("existing config is not overwritten", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := mocks.NewMockStore(ctrl)
		mockStore.EXPECT().Exists(gomock.Any(), networkGraphConfigKey).Return(true, nil)

		ds := New(mockStore)

		assert.NotNil(t, ds)
	})

	t.Run("missing config is created", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := mocks.NewMockStore(ctrl)
		mockStore.EXPECT().Exists(gomock.Any(), networkGraphConfigKey).Return(false, nil)
		mockStore.EXPECT().Upsert(gomock.Any(), &storage.NetworkGraphConfig{
			Id:                      networkGraphConfigKey,
			HideDefaultExternalSrcs: false,
		}).Return(nil)

		ds := New(mockStore)

		assert.NotNil(t, ds)
	})
}
