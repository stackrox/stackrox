package matcher

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stackrox/rox/scanner/datastore/postgres/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestGetVulnerabilityUpdates(t *testing.T) {
	now := time.Now().UTC()
	older := now.Add(-time.Hour)

	tests := map[string]struct {
		stored map[string]time.Time
		want   map[string]time.Time
	}{
		"no bundles": {
			stored: map[string]time.Time{},
			want:   map[string]time.Time{},
		},
		"bundle filenames are converted to bundle names": {
			stored: map[string]time.Time{
				"nvd.json.zst":              older,
				"bundles/rhel-vex.json.zst": now,
			},
			want: map[string]time.Time{
				"nvd":      older,
				"rhel-vex": now,
			},
		},
		"most recent timestamp wins for duplicate bundle names": {
			stored: map[string]time.Time{
				"nvd.json.zst":         now,
				"bundles/nvd.json.zst": older,
			},
			want: map[string]time.Time{
				"nvd": now,
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			store := mocks.NewMockMatcherMetadataStore(gomock.NewController(t))
			store.EXPECT().GetVulnerabilityUpdates(gomock.Any()).Return(tc.stored, nil)
			m := &matcherImpl{metadataStore: store}

			got, err := m.GetVulnerabilityUpdates(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGetVulnerabilityUpdates_Error(t *testing.T) {
	store := mocks.NewMockMatcherMetadataStore(gomock.NewController(t))
	store.EXPECT().GetVulnerabilityUpdates(gomock.Any()).Return(nil, errors.New("some error"))
	m := &matcherImpl{metadataStore: store}

	_, err := m.GetVulnerabilityUpdates(context.Background())
	assert.Error(t, err)
}
