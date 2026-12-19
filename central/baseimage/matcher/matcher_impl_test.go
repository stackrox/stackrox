package matcher

import (
	"context"
	"testing"
	"time"

	"github.com/stackrox/rox/central/baseimage/datastore/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protoconv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestMatchWithBaseImages(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockDS := mocks.NewMockDataStore(ctrl)
	m := New(mockDS)
	ctx := context.Background()

	testCreatedTime := protoconv.ConvertTimeToTimestamp(time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC))

	tcs := []struct {
		desc      string
		imgLayers []string
		mockSetup func()
		expected  []*storage.BaseImage
	}{
		{
			desc:      "Match found: Base image layers are returned out of order",
			imgLayers: []string{"layer-A", "layer-B", "layer-C"},
			mockSetup: func() {
				mockDS.EXPECT().
					ListCandidateBaseImages(gomock.Any(), "layer-A").
					Return([]*storage.BaseImage{
						{
							Id:             "base-1",
							Repository:     "rhel",
							Tag:            "8",
							ManifestDigest: "sha-base",
							Created:        testCreatedTime,
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "layer-B", Index: 1}, // Index 1 comes first in slice
								{LayerDigest: "layer-A", Index: 0}, // Index 0 comes second
							},
						},
					}, nil)
			},
			expected: []*storage.BaseImage{
				{
					Id:             "base-1",
					Repository:     "rhel",
					Tag:            "8",
					ManifestDigest: "sha-base",
					Created:        testCreatedTime,
				},
			},
		},
		{
			desc:      "No match: Layers match content but not order (index check)",
			imgLayers: []string{"layer-A", "layer-B", "layer-C"},
			mockSetup: func() {
				mockDS.EXPECT().
					ListCandidateBaseImages(gomock.Any(), "layer-A").
					Return([]*storage.BaseImage{
						{
							Id: "wrong-order-base",
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "layer-A", Index: 1}, // A is at Index 1
								{LayerDigest: "layer-B", Index: 0}, // B is at Index 0
							},
						},
					}, nil)
			},
			expected: nil, // Should fail because imgLayers[0] (A) != sorted layers[0] (B)
		},
		{
			desc:      "Multiple candidates: One matches, one does not",
			imgLayers: []string{"L1", "L2", "L3"},
			mockSetup: func() {
				mockDS.EXPECT().
					ListCandidateBaseImages(gomock.Any(), "L1").
					Return([]*storage.BaseImage{
						{
							Id: "match",
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "L1", Index: 0},
								{LayerDigest: "L2", Index: 1},
							},
						},
						{
							Id: "no-match-different-content",
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "L1", Index: 0},
								{LayerDigest: "LX", Index: 1},
							},
						},
					}, nil)
			},
			expected: []*storage.BaseImage{
				{Id: "match"},
			},
		},
		{
			desc:      "Self-match prevention: Exact layer count and content",
			imgLayers: []string{"L1", "L2"},
			mockSetup: func() {
				mockDS.EXPECT().
					ListCandidateBaseImages(gomock.Any(), "L1").
					Return([]*storage.BaseImage{
						{
							Id: "identical",
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "L1", Index: 0},
								{LayerDigest: "L2", Index: 1},
							},
						},
					}, nil)
			},
			expected: nil,
		}, {
			desc:      "Max layers only: Returns 3-layer match and ignores 2-layer match",
			imgLayers: []string{"L1", "L2", "L3", "L4"},
			mockSetup: func() {
				mockDS.EXPECT().
					ListCandidateBaseImages(gomock.Any(), "L1").
					Return([]*storage.BaseImage{
						{
							Id: "short-match", // 2 layers
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "L1", Index: 0},
								{LayerDigest: "L2", Index: 1},
							},
						},
						{
							Id: "long-match", // 3 layers - the winner
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "L1", Index: 0},
								{LayerDigest: "L2", Index: 1},
								{LayerDigest: "L3", Index: 2},
							},
						},
					}, nil)
			},
			expected: []*storage.BaseImage{
				{Id: "long-match"},
			},
		},
		{
			desc:      "Max layers only: Returns multiple matches if they have same max length",
			imgLayers: []string{"L1", "L2", "L3"},
			mockSetup: func() {
				mockDS.EXPECT().
					ListCandidateBaseImages(gomock.Any(), "L1").
					Return([]*storage.BaseImage{
						{
							Id: "match-A",
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "L1", Index: 0},
								{LayerDigest: "L2", Index: 1},
							},
						},
						{
							Id: "match-B",
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "L1", Index: 0},
								{LayerDigest: "L2", Index: 1},
							},
						},
						{
							Id: "too-short",
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "L1", Index: 0},
							},
						},
					}, nil)
			},
			expected: []*storage.BaseImage{
				{Id: "match-A"},
				{Id: "match-B"},
			},
		},
		{
			desc:      "Cross-arch: workload matches the base image sharing its first layer, with its architecture",
			imgLayers: []string{"arm-1", "arm-2", "arm-app"},
			mockSetup: func() {
				// The datastore only returns base images whose first layer matches the
				// query digest; an arm64 workload's first layer indexes only arm64 rows.
				mockDS.EXPECT().
					ListCandidateBaseImages(gomock.Any(), "arm-1").
					Return([]*storage.BaseImage{
						{
							Id:           "arm-base",
							Architecture: "arm64",
							Layers: []*storage.BaseImageLayer{
								{LayerDigest: "arm-1", Index: 0},
								{LayerDigest: "arm-2", Index: 1},
							},
						},
					}, nil)
			},
			expected: []*storage.BaseImage{
				{Id: "arm-base", Architecture: "arm64"},
			},
		},
	}

	for _, tc := range tcs {
		t.Run(tc.desc, func(t *testing.T) {
			tc.mockSetup()

			actual, _ := m.MatchWithBaseImages(ctx, tc.imgLayers)

			if tc.expected == nil {
				assert.Empty(t, actual)
			} else {
				require.Equal(t, len(tc.expected), len(actual))
				for i := range tc.expected {
					assert.Equal(t, tc.expected[i].GetId(), actual[i].GetId())
					if tc.expected[i].GetRepository() != "" {
						assert.Equal(t, tc.expected[i].GetRepository(), actual[i].GetRepository())
						assert.Equal(t, tc.expected[i].GetTag(), actual[i].GetTag())
					}
					if tc.expected[i].GetCreated() != nil {
						assert.Equal(t, tc.expected[i].GetCreated(), actual[i].GetCreated())
					}
					if tc.expected[i].GetArchitecture() != "" {
						assert.Equal(t, tc.expected[i].GetArchitecture(), actual[i].GetArchitecture())
					}
				}
			}
		})
	}
}
