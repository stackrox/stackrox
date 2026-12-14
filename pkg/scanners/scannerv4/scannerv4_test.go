package scannerv4

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/stackrox/rox/generated/api/v1"
	v4 "github.com/stackrox/rox/generated/internalapi/scanner/v4"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/scannerv4/client"
	s4ClientMocks "github.com/stackrox/rox/pkg/scannerv4/client/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestGetVulnDefinitionsInfo(t *testing.T) {
	errExpected := true
	var noErr error
	var noMetadata *v4.Metadata
	tmsFromTime, _ := protocompat.ConvertTimeToTimestampOrError(time.Time{})
	testCases := []struct {
		desc         string
		clientRet    *v4.Metadata
		clientRetErr error
		errExpected  bool
	}{
		{
			"error when client returns error",
			noMetadata, errors.New("fake"), errExpected,
		},
		{
			"error when client returns nil metadata",
			noMetadata, noErr, errExpected,
		},
		{
			"error when client returns nil last vuln update",
			&v4.Metadata{}, noErr, errExpected,
		},
		{
			"error when client returns zero last vuln update",
			&v4.Metadata{LastVulnerabilityUpdate: protocompat.GetProtoTimestampZero()}, noErr, errExpected,
		},
		{
			"error when client returns zero last vuln update (from time)",
			&v4.Metadata{LastVulnerabilityUpdate: tmsFromTime}, noErr, errExpected,
		},
		{
			"success when client returns valid last vuln update",
			&v4.Metadata{LastVulnerabilityUpdate: protocompat.TimestampNow()}, noErr, !errExpected,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			scannerClient := s4ClientMocks.NewMockScanner(ctrl)
			scannerClient.EXPECT().GetMatcherMetadata(gomock.Any()).Return(tc.clientRet, tc.clientRetErr)
			s := scannerv4{scannerClient: scannerClient}

			vdi, err := s.GetVulnDefinitionsInfo()
			if tc.errExpected {
				if tc.clientRetErr != nil {
					require.ErrorContains(t, err, tc.clientRetErr.Error())
				} else {
					require.ErrorContains(t, err, "timestamp")
				}
				assert.Nil(t, vdi)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.clientRet.GetLastVulnerabilityUpdate().AsTime(), vdi.GetLastUpdatedTimestamp().AsTime())
			}
		})
	}

}

func TestGetVulnDefinitionsInfo_SourcesWithoutAggregate(t *testing.T) {
	now := protocompat.TimestampNow()

	ctrl := gomock.NewController(t)
	scannerClient := s4ClientMocks.NewMockScanner(ctrl)
	scannerClient.EXPECT().GetMatcherMetadata(gomock.Any()).Return(&v4.Metadata{
		// Epoch: the oldest source time is unknown, e.g. after a timestamp reset.
		LastVulnerabilityUpdate: protocompat.GetProtoTimestampZero(),
		VulnerabilityBundleUpdates: []*v4.VulnerabilityBundleUpdate{
			{Name: "nvd", LastUpdate: protocompat.GetProtoTimestampZero()},
			{Name: "rhel-vex", LastUpdate: now},
		},
	}, nil)
	s := scannerv4{scannerClient: scannerClient}

	vdi, err := s.GetVulnDefinitionsInfo()
	require.NoError(t, err)
	protoassert.Equal(t, &v1.VulnDefinitionsInfo{
		Sources: []*v1.VulnDefinitionsInfo_Source{
			{Name: "nvd"},
			{Name: "rhel-vex", LastUpdatedTimestamp: now},
		},
	}, vdi)
}

func TestGetVulnDefinitionsInfo_Sources(t *testing.T) {
	now := protocompat.TimestampNow()
	olderTime := now.AsTime().Add(-time.Hour)
	older := protocompat.ConvertTimeToTimestampOrNil(&olderTime)

	ctrl := gomock.NewController(t)
	scannerClient := s4ClientMocks.NewMockScanner(ctrl)
	scannerClient.EXPECT().GetMatcherMetadata(gomock.Any()).Return(&v4.Metadata{
		LastVulnerabilityUpdate: older,
		VulnerabilityBundleUpdates: []*v4.VulnerabilityBundleUpdate{
			{Name: "never-loaded", LastUpdate: protocompat.GetProtoTimestampZero()},
			{Name: "nvd", LastUpdate: older},
			{Name: "rhel-vex", LastUpdate: now},
		},
	}, nil)
	s := scannerv4{scannerClient: scannerClient}

	vdi, err := s.GetVulnDefinitionsInfo()
	require.NoError(t, err)
	protoassert.Equal(t, &v1.VulnDefinitionsInfo{
		LastUpdatedTimestamp: older,
		Sources: []*v1.VulnDefinitionsInfo_Source{
			{Name: "never-loaded"},
			{Name: "nvd", LastUpdatedTimestamp: older},
			{Name: "rhel-vex", LastUpdatedTimestamp: now},
		},
	}, vdi)
}

func TestScanSBOM(t *testing.T) {
	vulnReport := &v4.VulnerabilityReport{
		HashId: "test-hash-id",
		Contents: &v4.Contents{
			Packages: map[string]*v4.Package{
				"p1": {Name: "pkg-a", Version: "1.0.0"},
			},
		},
		PackageVulnerabilities: map[string]*v4.StringList{
			"p1": {Values: []string{"v1"}},
		},
		Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
			"v1": {
				Name:               "CVE-2024-0001",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT,
			},
		},
	}

	tests := map[string]struct {
		reader       func() *strings.Reader
		readerErr    bool
		clientRet    *v4.VulnerabilityReport
		clientRetErr error
		wantErr      string
	}{
		"success": {
			reader:    func() *strings.Reader { return strings.NewReader(`{"fake":"sbom"}`) },
			clientRet: vulnReport,
		},
		"client error": {
			reader:       func() *strings.Reader { return strings.NewReader(`{"fake":"sbom"}`) },
			clientRetErr: errors.New("matcher unavailable"),
			wantErr:      "scanning sbom",
		},
		"reader error": {
			readerErr: true,
			wantErr:   "reading sbom",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			scannerClient := s4ClientMocks.NewMockScanner(ctrl)

			if tc.readerErr {
				s := scannerv4{scannerClient: scannerClient}
				resp, err := s.ScanSBOM(context.Background(), iotest.ErrReader(errors.New("bad reader")), "application/json")
				require.ErrorContains(t, err, tc.wantErr)
				assert.Nil(t, resp)
				return
			}

			scannerClient.EXPECT().
				ScanSBOM(gomock.Any(), gomock.Any(), gomock.Eq("application/json"), gomock.Any()).
				Return(tc.clientRet, tc.clientRetErr)

			s := scannerv4{scannerClient: scannerClient}
			resp, err := s.ScanSBOM(context.Background(), tc.reader(), "application/json")

			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Nil(t, resp)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, "test-hash-id", resp.GetId())
			require.NotNil(t, resp.GetScan())
			assert.NotEmpty(t, resp.GetScan().GetComponents())
			for _, c := range resp.GetScan().GetComponents() {
				for _, v := range c.GetVulns() {
					assert.Equal(t, storage.EmbeddedVulnerability_UNKNOWN_VULNERABILITY, v.GetVulnerabilityType())
				}
			}
		})
	}
}

// TestGetVirtualMachineScan_Success tests the successful enrichment flow.
// The test verifies that the enricher correctly converts vulnerability reports to VM scans
// by creating index reports with different package configurations and checking that:
//  1. The correct number of components are created (one per package in the index report)
//  2. Vulnerabilities are properly distributed across components using the helper function
//     createVulnerabilityReportFromIndexReport, which cycles through packages when assigning vulns
//  3. VM notes are properly cleared and scan notes are converted from vulnerability report notes
//  4. Scan metadata is set correctly
func TestGetVirtualMachineScan_Success(t *testing.T) {
	tests := []struct {
		name                         string
		vm                           *storage.VirtualMachine
		indexReport                  *v4.IndexReport
		expectedVulnerabilitiesCount int
		expectedScanNotesCount       int
		expectedOS                   string
	}{
		{
			name: "successful enrichment with vulnerabilities",
			vm: &storage.VirtualMachine{
				Id:   "vm-id-1",
				Name: "test-vm",
			},
			indexReport: &v4.IndexReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"pkg-1": {
							Id:      "pkg-1",
							Name:    "libssl",
							Version: "1.1.1",
						},
						"pkg-2": {
							Id:      "pkg-2",
							Name:    "curl",
							Version: "7.68.0",
						},
					},
				},
			},
			expectedVulnerabilitiesCount: 3,
			expectedScanNotesCount:       0,
			expectedOS:                   "unknown",
		},
		{
			name: "successful enrichment with no vulnerabilities",
			vm: &storage.VirtualMachine{
				Id:   "vm-id-2",
				Name: "clean-vm",
			},
			indexReport: &v4.IndexReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"pkg-safe": {
							Id:      "pkg-safe",
							Name:    "safe-package",
							Version: "1.0.0",
						},
					},
				},
			},
			expectedVulnerabilitiesCount: 0,
			expectedScanNotesCount:       0,
			expectedOS:                   "unknown",
		},
		{
			name: "enrichment with empty package list",
			vm: &storage.VirtualMachine{
				Id:   "vm-id-3",
				Name: "empty-vm",
			},
			indexReport: &v4.IndexReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{},
				},
			},
			expectedVulnerabilitiesCount: 0,
			expectedScanNotesCount:       0,
			expectedOS:                   "unknown",
		},
		{
			name: "enrichment with scan notes",
			vm: &storage.VirtualMachine{
				Id:   "vm-id-4",
				Name: "noted-vm",
			},
			indexReport: &v4.IndexReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"pkg-1": {
							Id:      "pkg-1",
							Name:    "test-package",
							Version: "1.0.0",
						},
					},
				},
			},
			expectedVulnerabilitiesCount: 0,
			expectedScanNotesCount:       2,
			expectedOS:                   "unknown",
		},
		{
			name: "enrichment with multiple scan notes",
			vm: &storage.VirtualMachine{
				Id:   "vm-id-5",
				Name: "multi-noted-vm",
			},
			indexReport: &v4.IndexReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"pkg-1": {
							Id:      "pkg-1",
							Name:    "another-package",
							Version: "2.0.0",
						},
					},
				},
			},
			expectedVulnerabilitiesCount: 1,
			expectedScanNotesCount:       4, // Test with 4 notes to show cycling
			expectedOS:                   "unknown",
		},
		{
			name: "enrichment with single distribution",
			vm: &storage.VirtualMachine{
				Id:   "vm-id-6",
				Name: "distributed-vm",
			},
			indexReport: &v4.IndexReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"pkg-1": {
							Id:      "pkg-1",
							Name:    "dist-package",
							Version: "3.0.0",
						},
					},
					Distributions: map[string]*v4.Distribution{
						"rhel-9": {
							Id:        "rhel-9",
							Did:       "rhel",
							VersionId: "9",
						},
					},
				},
			},
			expectedVulnerabilitiesCount: 0,
			expectedScanNotesCount:       0,
			expectedOS:                   "rhel:9",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			// Create vulnerability report with expected vulnerabilities and notes
			vulnReport := createVulnerabilityReportFromIndexReport(tt.indexReport, tt.expectedVulnerabilitiesCount)

			// Add notes based on expected count
			vulnReport.Notes = make([]v4.VulnerabilityReport_Note, tt.expectedScanNotesCount)
			for i := range tt.expectedScanNotesCount {
				// Cycle through available note types
				noteTypes := []v4.VulnerabilityReport_Note{
					v4.VulnerabilityReport_NOTE_OS_UNKNOWN,
					v4.VulnerabilityReport_NOTE_OS_UNSUPPORTED,
					v4.VulnerabilityReport_NOTE_UNSPECIFIED,
				}
				vulnReport.Notes[i] = noteTypes[i%len(noteTypes)]
			}

			mockClient := s4ClientMocks.NewMockScanner(ctrl)
			mockClient.EXPECT().GetVulnerabilities(gomock.Any(), gomock.Any(), gomock.Any()).Return(vulnReport, nil)

			scanner := &scannerv4{scannerClient: mockClient}
			scan, err := scanner.GetVirtualMachineScan(tt.vm, tt.indexReport)
			require.NoError(t, err)

			tt.vm.Scan = scan

			// Verify the scan was created
			require.NotNil(t, tt.vm.GetScan())
			expectedComponentsCount := len(tt.indexReport.GetContents().GetPackages())
			assert.Equal(t, expectedComponentsCount, len(tt.vm.GetScan().GetComponents()))

			// Count total vulnerabilities across all components
			totalVulns := 0
			for _, component := range tt.vm.GetScan().GetComponents() {
				totalVulns += len(component.GetVulnerabilities())
			}
			assert.Equal(t, tt.expectedVulnerabilitiesCount, totalVulns)

			// Verify VM notes are cleared
			assert.Empty(t, tt.vm.GetNotes())

			// Verify scan notes count
			assert.Len(t, tt.vm.GetScan().GetNotes(), tt.expectedScanNotesCount)

			// Verify scan metadata
			assert.NotNil(t, tt.vm.GetScan().GetScanTime())
			assert.Equal(t, tt.expectedOS, tt.vm.GetScan().GetOperatingSystem())
		})
	}
}

func TestGetVirtualMachineScan_Errors(t *testing.T) {
	tests := []struct {
		name          string
		vm            *storage.VirtualMachine
		indexReport   *v4.IndexReport
		setupMock     func(*s4ClientMocks.MockScanner)
		useNilClient  bool
		expectedError string
		expectedNotes []storage.VirtualMachine_Note
	}{
		{
			name: "nil scanner client",
			vm: &storage.VirtualMachine{
				Id:   "vm-id",
				Name: "test-vm",
			},
			indexReport: &v4.IndexReport{
				Contents: &v4.Contents{},
			},
			useNilClient:  true,
			expectedError: "Scanner V4 client not available for VM enrichment",
			expectedNotes: []storage.VirtualMachine_Note{storage.VirtualMachine_MISSING_SCAN_DATA},
		},
		{
			name: "nil index report",
			vm: &storage.VirtualMachine{
				Id:   "vm-id",
				Name: "test-vm",
			},
			indexReport: nil,
			setupMock: func(mockClient *s4ClientMocks.MockScanner) {
				// No expectations since we should fail before calling scanner
			},
			expectedError: "index report is required for VM scanning",
			expectedNotes: []storage.VirtualMachine_Note{storage.VirtualMachine_MISSING_SCAN_DATA},
		},
		{
			name: "scanner client returns error",
			vm: &storage.VirtualMachine{
				Id:   "vm-id",
				Name: "test-vm",
			},
			indexReport: &v4.IndexReport{
				Contents: &v4.Contents{},
			},
			setupMock: func(mockClient *s4ClientMocks.MockScanner) {
				mockClient.EXPECT().GetVulnerabilities(gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, errors.New("scanner service unavailable"))
			},
			expectedError: "failed to get vulnerability report for VM",
			expectedNotes: []storage.VirtualMachine_Note{storage.VirtualMachine_MISSING_SCAN_DATA},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			scanner := &scannerv4{
				name: "test scanner",
			}
			if tt.useNilClient {
				scanner.scannerClient = nil
			} else {
				mockClient := s4ClientMocks.NewMockScanner(ctrl)
				if tt.setupMock != nil {
					tt.setupMock(mockClient)
				}
				scanner.scannerClient = mockClient
			}

			scan, err := scanner.GetVirtualMachineScan(tt.vm, tt.indexReport)
			assert.Nil(t, scan)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.expectedError)
		})
	}
}

func TestVMDigestParsing(t *testing.T) {
	// Test that the VM mock digest can be parsed correctly
	digest, err := name.NewDigest(mockVirtualMachineDigest)
	require.NoError(t, err)
	assert.Contains(t, digest.String(), "vm-registry/repository@sha256:")
}

func TestGetVirtualMachineScan_ComponentConversion(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	vm := &storage.VirtualMachine{
		Id:   "vm-id",
		Name: "test-vm",
	}

	indexReport := &v4.IndexReport{
		Contents: &v4.Contents{
			Packages: map[string]*v4.Package{
				"pkg-1": {
					Id:      "pkg-1",
					Name:    "openssl",
					Version: "1.1.1f",
				},
				"pkg-2": {
					Id:      "pkg-2",
					Name:    "libssl",
					Version: "1.1.1f",
				},
			},
		},
	}

	vulnReport := &v4.VulnerabilityReport{
		Contents: indexReport.GetContents(),
		PackageVulnerabilities: map[string]*v4.StringList{
			"pkg-1": {Values: []string{"vuln-1", "vuln-2"}},
			"pkg-2": {Values: []string{"vuln-1"}}, // Shared vulnerability
		},
		Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
			"vuln-1": {
				Name:               "CVE-2021-1234",
				Description:        "Critical SSL vulnerability",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_CRITICAL,
				Link:               "https://cve.mitre.org/cgi-bin/cvename.cgi?name=CVE-2021-1234",
				Issued:             protocompat.TimestampNow(),
				FixedInVersion:     "1.1.1g",
			},
			"vuln-2": {
				Name:               "CVE-2021-5678",
				Description:        "Moderate SSL vulnerability",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_MODERATE,
				Issued:             protocompat.TimestampNow(),
			},
		},
		Notes: []v4.VulnerabilityReport_Note{},
	}

	mockClient := s4ClientMocks.NewMockScanner(ctrl)
	mockClient.EXPECT().GetVulnerabilities(gomock.Any(), gomock.Any(), gomock.Any()).Return(vulnReport, nil)

	scanner := &scannerv4{scannerClient: mockClient}

	scan, err := scanner.GetVirtualMachineScan(vm, indexReport)
	require.NoError(t, err)

	vm.Scan = scan

	// Verify component details
	expectedPackages := indexReport.GetContents().GetPackages()
	require.Len(t, vm.GetScan().GetComponents(), len(expectedPackages))

	// Check first component
	var pkg *storage.EmbeddedVirtualMachineScanComponent
	for _, component := range vm.GetScan().GetComponents() {
		if component.GetName() == "openssl" {
			pkg = component
			break
		}
	}
	assert.NotNil(t, pkg)
	expectedPkg := expectedPackages["pkg-1"]
	assert.Equal(t, expectedPkg.GetName(), pkg.GetName())
	assert.Equal(t, expectedPkg.GetVersion(), pkg.GetVersion())
	assert.Len(t, pkg.GetVulnerabilities(), 2) // pkg-1 has vuln-1 and vuln-2
	// Verify vulnerability details from the vulnerability report
	criticalVuln := pkg.GetVulnerabilities()[0]
	expectedVuln := vulnReport.GetVulnerabilities()["vuln-1"]
	assert.Equal(t, expectedVuln.GetName(), criticalVuln.GetCveBaseInfo().GetCve())
	assert.Equal(t, expectedVuln.GetDescription(), criticalVuln.GetCveBaseInfo().GetSummary())
	assert.Equal(t, storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY, criticalVuln.GetSeverity())
	assert.NotNil(t, criticalVuln.GetSetFixedBy())
	if fixedBy, ok := criticalVuln.GetSetFixedBy().(*storage.VirtualMachineVulnerability_FixedBy); ok {
		assert.Equal(t, expectedVuln.GetFixedInVersion(), fixedBy.FixedBy)
	}

	// Check second component
	for _, component := range vm.GetScan().GetComponents() {
		if component.GetName() == "libssl" {
			pkg = component
			break
		}
	}
	assert.NotNil(t, pkg)
	expectedPkg = expectedPackages["pkg-2"]
	assert.Equal(t, expectedPkg.GetName(), pkg.GetName())
	assert.Equal(t, expectedPkg.GetVersion(), pkg.GetVersion())
	assert.Len(t, pkg.GetVulnerabilities(), 1) // pkg-2 has only vuln-1

}

func TestGetVirtualMachineScan_Timeout(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	vm := &storage.VirtualMachine{
		Id:   "vm-id",
		Name: "test-vm",
	}

	indexReport := &v4.IndexReport{
		Contents: &v4.Contents{},
	}

	// Create a scanner client that simulates timeout
	mockClient := s4ClientMocks.NewMockScanner(ctrl)
	mockClient.EXPECT().GetVulnerabilities(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, context.DeadlineExceeded)

	scanner := &scannerv4{scannerClient: mockClient}

	scan, err := scanner.GetVirtualMachineScan(vm, indexReport)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get vulnerability report for VM")
	assert.Nil(t, scan)
}

func TestGetVirtualMachineScan_EmptyNameUsesID(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := s4ClientMocks.NewMockScanner(ctrl)
	mockClient.EXPECT().GetVulnerabilities(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("scanner service unavailable"))

	scanner := &scannerv4{scannerClient: mockClient}
	scan, err := scanner.GetVirtualMachineScan(&storage.VirtualMachine{Id: "vm-id"}, &v4.IndexReport{Contents: &v4.Contents{}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `failed to get vulnerability report for VM "vm-id"`)
	assert.Nil(t, scan)
}

func TestNewVirtualMachineScanner(t *testing.T) {
	t.Run("successful creation", func(it *testing.T) {
		ctrl := gomock.NewController(t)
		mockClient := s4ClientMocks.NewMockScanner(ctrl)
		getter := func(string) (client.Scanner, error) {
			return mockClient, nil
		}
		scanner, err := newVirtualMachineScanner(getter)
		assert.NoError(it, err)
		assert.NotNil(it, scanner)
	})
	t.Run("failed creation", func(it *testing.T) {
		testErr := errors.New("test error")
		getter := func(string) (client.Scanner, error) {
			return nil, testErr
		}
		scanner, err := newVirtualMachineScanner(getter)
		assert.ErrorIs(it, err, testErr)
		assert.Nil(it, scanner)
	})
}

// createVulnerabilityReportFromIndexReport creates a vulnerability report for testing.
// It distributes the specified number of vulnerabilities across the packages in the index report
// using round-robin assignment (vuln i goes to package i % len(packages)).
// This ensures vulnerabilities are spread across components for realistic test scenarios.
func createVulnerabilityReportFromIndexReport(indexReport *v4.IndexReport, vulnCount int) *v4.VulnerabilityReport {
	vulns := make(map[string]*v4.VulnerabilityReport_Vulnerability)
	packageVulns := make(map[string]*v4.StringList)

	packages := indexReport.GetContents().GetPackages()
	if len(packages) == 0 {
		packages = map[string]*v4.Package{} // Empty packages for testing
	}

	// Create vulnerabilities and distribute them across the actual packages
	keys := slices.Collect(maps.Keys(packages))
	for i := range vulnCount {
		vulnID := fmt.Sprintf("vuln-%d", i)

		vulns[vulnID] = &v4.VulnerabilityReport_Vulnerability{
			Name:               fmt.Sprintf("CVE-2021-%04d", 1000+i),
			Description:        fmt.Sprintf("Test vulnerability %d", i),
			NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_MODERATE,
			Issued:             protocompat.TimestampNow(),
		}

		// Distribute vulnerabilities across available packages, or create test packages if none exist
		if len(packages) > 0 {
			pkgID := packages[keys[i%len(packages)]].GetId()
			if packageVulns[pkgID] == nil {
				packageVulns[pkgID] = &v4.StringList{Values: []string{}}
			}
			packageVulns[pkgID].Values = append(packageVulns[pkgID].Values, vulnID)
		}
	}

	return &v4.VulnerabilityReport{
		Contents:               indexReport.GetContents(),
		PackageVulnerabilities: packageVulns,
		Vulnerabilities:        vulns,
		Notes:                  []v4.VulnerabilityReport_Note{},
	}
}
