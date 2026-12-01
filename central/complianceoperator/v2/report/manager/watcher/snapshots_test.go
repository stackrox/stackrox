package watcher

import (
	"testing"
	"time"

	snapshotMocks "github.com/stackrox/rox/central/complianceoperator/v2/report/datastore/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestScanRunAlreadyReported(t *testing.T) {
	ctx := t.Context()

	startTime := func(seconds int64) *protocompat.Timestamp {
		return timestamppb.New(time.Unix(seconds, 0).UTC())
	}

	cases := map[string]struct {
		snapshots []*storage.ComplianceOperatorReportSnapshotV2
		scanRefID string
		startTime *protocompat.Timestamp
		expected  bool
	}{
		"no snapshots": {
			scanRefID: "scan-ref",
			startTime: startTime(100),
			expected:  false,
		},
		"snapshot with same scan ref and equal start time": {
			snapshots: []*storage.ComplianceOperatorReportSnapshotV2{
				{
					Scans: []*storage.ComplianceOperatorReportSnapshotV2_Scan{
						{ScanRefId: "scan-ref", LastStartedTime: timestamppb.New(time.Unix(100, 0).UTC())},
					},
				},
			},
			scanRefID: "scan-ref",
			startTime: startTime(100),
			expected:  true,
		},
		"snapshot with same scan ref and newer start time": {
			snapshots: []*storage.ComplianceOperatorReportSnapshotV2{
				{
					Scans: []*storage.ComplianceOperatorReportSnapshotV2_Scan{
						{ScanRefId: "scan-ref", LastStartedTime: timestamppb.New(time.Unix(200, 0).UTC())},
					},
				},
			},
			scanRefID: "scan-ref",
			startTime: startTime(100),
			expected:  true,
		},
		"snapshot with same scan ref but older start time": {
			snapshots: []*storage.ComplianceOperatorReportSnapshotV2{
				{
					Scans: []*storage.ComplianceOperatorReportSnapshotV2_Scan{
						{ScanRefId: "scan-ref", LastStartedTime: timestamppb.New(time.Unix(50, 0).UTC())},
					},
				},
			},
			scanRefID: "scan-ref",
			startTime: startTime(100),
			expected:  false,
		},
		"snapshot with a different scan ref": {
			snapshots: []*storage.ComplianceOperatorReportSnapshotV2{
				{
					Scans: []*storage.ComplianceOperatorReportSnapshotV2_Scan{
						{ScanRefId: "another-scan-ref", LastStartedTime: timestamppb.New(time.Unix(200, 0).UTC())},
					},
				},
			},
			scanRefID: "scan-ref",
			startTime: startTime(100),
			expected:  false,
		},
		"nil start time matches any recorded run of the scan": {
			snapshots: []*storage.ComplianceOperatorReportSnapshotV2{
				{
					Scans: []*storage.ComplianceOperatorReportSnapshotV2_Scan{
						{ScanRefId: "scan-ref", LastStartedTime: timestamppb.New(time.Unix(50, 0).UTC())},
					},
				},
			},
			scanRefID: "scan-ref",
			startTime: nil,
			expected:  true,
		},
	}
	for tName, tCase := range cases {
		t.Run(tName, func(tt *testing.T) {
			ctrl := gomock.NewController(tt)
			snapshotDS := snapshotMocks.NewMockDataStore(ctrl)
			snapshotDS.EXPECT().SearchSnapshots(gomock.Any(), gomock.Any()).Times(1).Return(tCase.snapshots, nil)
			handled, err := ScanRunAlreadyReported(ctx, snapshotDS, "scan-config-id", tCase.scanRefID, tCase.startTime)
			require.NoError(tt, err)
			assert.Equal(tt, tCase.expected, handled)
		})
	}
}
