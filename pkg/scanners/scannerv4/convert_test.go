package scannerv4

import (
	"fmt"
	"testing"
	"time"

	rheljava "github.com/quay/claircore/rhel/java"
	v4 "github.com/stackrox/rox/generated/internalapi/scanner/v4"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/clair"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const scannerVersion = "indexer=4.8.3"

func TestNoPanic(t *testing.T) {
	assert.NotPanics(t, func() {
		imageScan(nil, nil, "")

		report := &v4.VulnerabilityReport{}
		imageScan(nil, report, scannerVersion)

		report.Contents = &v4.Contents{}
		imageScan(nil, report, scannerVersion)

		report.Contents.Packages = map[string]*v4.Package{}
		imageScan(nil, report, scannerVersion)

		report.Contents.Packages = map[string]*v4.Package{"1": {Id: "1"}}
		imageScan(nil, report, scannerVersion)

		report.PackageVulnerabilities = map[string]*v4.StringList{}
		imageScan(nil, report, scannerVersion)

		report.PackageVulnerabilities["1"] = &v4.StringList{}
		imageScan(nil, report, scannerVersion)

		report.PackageVulnerabilities["1"].Values = []string{}
		imageScan(nil, report, scannerVersion)

		report.PackageVulnerabilities["1"].Values = []string{"CVE1"}
		imageScan(nil, report, scannerVersion)
	})
}

func TestConvert(t *testing.T) {
	protoNow, err := protocompat.ConvertTimeToTimestampOrError(time.Now())
	require.NoError(t, err)

	testcases := []struct {
		name     string
		metadata *storage.ImageMetadata
		report   *v4.VulnerabilityReport
		expected *storage.ImageScan
	}{
		{
			name: "basic",
			metadata: &storage.ImageMetadata{
				V2: &storage.V2Metadata{},
				V1: &storage.V1Metadata{
					Layers: []*storage.ImageLayer{
						{Empty: false},
					},
				},
				LayerShas: []string{"hash"},
			},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Environments: map[string]*v4.Environment_List{
						"1": {
							Environments: []*v4.Environment{
								{
									PackageDb:    "maven:opt/java/pkg.jar",
									IntroducedIn: "hash",
								},
							},
						},
					},
					Distributions: map[string]*v4.Distribution{
						"0": {
							Did:       "rhel",
							VersionId: "9",
						},
					},
					Packages: map[string]*v4.Package{
						"1": {
							Id:      "1",
							Name:    "my-java-pkg",
							Version: "1.2.3",
						},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"CVE1-ID": {
						Id:                 "CVE1-ID",
						Name:               "CVE1-Name",
						FixedInVersion:     "v99",
						FixedDate:          protoNow,
						NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT,
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"1": {
						Values: []string{"CVE1-ID"},
					},
				},
			},
			expected: &storage.ImageScan{
				Components: []*storage.EmbeddedImageScanComponent{
					{
						Name:          "my-java-pkg",
						Version:       "1.2.3",
						Source:        storage.SourceType_JAVA,
						Location:      "opt/java/pkg.jar",
						HasLayerIndex: &storage.EmbeddedImageScanComponent_LayerIndex{LayerIndex: 0},
						Vulns: []*storage.EmbeddedVulnerability{
							{
								Cve:                   "CVE1-Name",
								VulnerabilityType:     storage.EmbeddedVulnerability_IMAGE_VULNERABILITY,
								Severity:              storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
								SetFixedBy:            &storage.EmbeddedVulnerability_FixedBy{FixedBy: "v99"},
								FixAvailableTimestamp: protoNow,
							},
						},
					},
				},
				OperatingSystem: "rhel:9",
			},
		},
		{
			name: "deprecated",
			metadata: &storage.ImageMetadata{
				V2: &storage.V2Metadata{},
				V1: &storage.V1Metadata{
					Layers: []*storage.ImageLayer{
						{Empty: false},
					},
				},
				LayerShas: []string{"hash"},
			},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					EnvironmentsDEPRECATED: map[string]*v4.Environment_List{
						"1": {
							Environments: []*v4.Environment{
								{
									PackageDb:    "maven:opt/java/pkg.jar",
									IntroducedIn: "hash",
								},
							},
						},
					},
					DistributionsDEPRECATED: []*v4.Distribution{
						{
							Did:       "rhel",
							VersionId: "9",
						},
					},
					PackagesDEPRECATED: []*v4.Package{
						{
							Id:      "1",
							Name:    "my-java-pkg",
							Version: "1.2.3",
						},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"CVE1-ID": {
						Id:                 "CVE1-ID",
						Name:               "CVE1-Name",
						FixedInVersion:     "v99",
						NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT,
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"1": {
						Values: []string{"CVE1-ID"},
					},
				},
			},
			expected: &storage.ImageScan{
				Components: []*storage.EmbeddedImageScanComponent{
					{
						Name:          "my-java-pkg",
						Version:       "1.2.3",
						Source:        storage.SourceType_JAVA,
						Location:      "opt/java/pkg.jar",
						HasLayerIndex: &storage.EmbeddedImageScanComponent_LayerIndex{LayerIndex: 0},
						Vulns: []*storage.EmbeddedVulnerability{
							{
								Cve:                   "CVE1-Name",
								VulnerabilityType:     storage.EmbeddedVulnerability_IMAGE_VULNERABILITY,
								Severity:              storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
								SetFixedBy:            &storage.EmbeddedVulnerability_FixedBy{FixedBy: "v99"},
								FixAvailableTimestamp: nil,
							},
						},
					},
				},
				OperatingSystem: "rhel:9",
			},
		},
		{
			name: "prefer non-deprecated",
			metadata: &storage.ImageMetadata{
				V2: &storage.V2Metadata{},
				V1: &storage.V1Metadata{
					Layers: []*storage.ImageLayer{
						{Empty: false},
					},
				},
				LayerShas: []string{"hash"},
			},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Environments: map[string]*v4.Environment_List{
						"1": {
							Environments: []*v4.Environment{
								{
									PackageDb:    "maven:opt/java/pkg.jar",
									IntroducedIn: "hash",
								},
							},
						},
					},
					EnvironmentsDEPRECATED: map[string]*v4.Environment_List{
						"1": {
							Environments: []*v4.Environment{
								{
									PackageDb:    "maven:opt/java/pkg2.jar",
									IntroducedIn: "hash",
								},
							},
						},
					},
					Distributions: map[string]*v4.Distribution{
						"0": {
							Did:       "rhel",
							VersionId: "9",
						},
					},
					DistributionsDEPRECATED: []*v4.Distribution{
						{
							Did:       "rhel",
							VersionId: "10",
						},
					},
					Packages: map[string]*v4.Package{
						"1": {
							Id:      "1",
							Name:    "my-java-pkg",
							Version: "1.2.3",
						},
					},
					PackagesDEPRECATED: []*v4.Package{
						{
							Id:      "1",
							Name:    "my-java-pkg",
							Version: "1.2.4",
						},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"CVE1-ID": {
						Id:                 "CVE1-ID",
						Name:               "CVE1-Name",
						FixedInVersion:     "v99",
						NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT,
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"1": {
						Values: []string{"CVE1-ID"},
					},
				},
			},
			expected: &storage.ImageScan{
				Components: []*storage.EmbeddedImageScanComponent{
					{
						Name:          "my-java-pkg",
						Version:       "1.2.3",
						Source:        storage.SourceType_JAVA,
						Location:      "opt/java/pkg.jar",
						HasLayerIndex: &storage.EmbeddedImageScanComponent_LayerIndex{LayerIndex: 0},
						Vulns: []*storage.EmbeddedVulnerability{
							{
								Cve:               "CVE1-Name",
								VulnerabilityType: storage.EmbeddedVulnerability_IMAGE_VULNERABILITY,
								Severity:          storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
								SetFixedBy:        &storage.EmbeddedVulnerability_FixedBy{FixedBy: "v99"},
							},
						},
					},
				},
				OperatingSystem: "rhel:9",
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			got := imageScan(tc.metadata, tc.report, scannerVersion)
			protoassert.SlicesEqual(t, tc.expected.GetComponents(), got.GetComponents())
			assert.Equal(t, tc.expected.GetOperatingSystem(), got.GetOperatingSystem())
			assert.Equal(t, scannerVersion, got.GetScannerVersion())
		})
	}
}

func TestConvertRedHatJavaSBOM(t *testing.T) {
	report := &v4.VulnerabilityReport{
		Contents: &v4.Contents{
			Packages: map[string]*v4.Package{
				"java": {Id: "java", Name: "org.example:artifact", Version: "1.2.3"},
			},
			Environments: map[string]*v4.Environment_List{
				"java": {Environments: []*v4.Environment{{
					PackageDb:     "sbom:opt/java/app.cdx.json:lib/artifact.jar",
					RepositoryIds: []string{"rhel-java"},
				}}},
			},
			Repositories: map[string]*v4.Repository{
				"rhel-java": {Key: rheljava.RepositoryKey},
			},
		},
		Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
			"cve": {Id: "cve", Name: "CVE-2026-12345", Updater: "rhel-vex"},
		},
		PackageVulnerabilities: map[string]*v4.StringList{
			"java": {Values: []string{"cve"}},
		},
	}

	components := imageScan(nil, report, scannerVersion).GetComponents()
	require.Len(t, components, 1)
	assert.Equal(t, storage.SourceType_JAVA, components[0].GetSource())
	assert.Equal(t, "opt/java/app.cdx.json:lib/artifact.jar", components[0].GetLocation())
	require.Len(t, components[0].GetVulns(), 1)
	assert.Equal(t, "CVE-2026-12345", components[0].GetVulns()[0].GetCve())
	assert.Equal(t, "rhel-vex", components[0].GetVulns()[0].GetDatasource())
	assert.Equal(t, storage.VulnOrigin_VULN_ORIGIN_RED_HAT, components[0].GetVulns()[0].GetOrigin())
}

func TestRedHatJavaSourceRequiresRepository(t *testing.T) {
	const sbomPackageDB = "sbom:opt/java/app.cdx.json:lib/pkg.jar"
	testcases := map[string]struct {
		packageDB     string
		repositoryIDs []string
		wantSource    storage.SourceType
		wantLocation  string
	}{
		"Red Hat Java repository": {
			packageDB:     sbomPackageDB,
			repositoryIDs: []string{"other", "rhel-java"},
			wantSource:    storage.SourceType_JAVA,
			wantLocation:  "opt/java/app.cdx.json:lib/pkg.jar",
		},
		"unrelated repository": {
			packageDB:     sbomPackageDB,
			repositoryIDs: []string{"other"},
			wantSource:    storage.SourceType_OS,
			wantLocation:  sbomPackageDB,
		},
		"no repository": {
			packageDB:    sbomPackageDB,
			wantSource:   storage.SourceType_OS,
			wantLocation: sbomPackageDB,
		},
		"other prefix with Red Hat Java repository": {
			packageDB:     "other:opt/java/pkg.jar",
			repositoryIDs: []string{"rhel-java"},
			wantSource:    storage.SourceType_OS,
			wantLocation:  "other:opt/java/pkg.jar",
		},
	}
	for name, testcase := range testcases {
		t.Run(name, func(t *testing.T) {
			report := &v4.VulnerabilityReport{Contents: &v4.Contents{
				Packages: map[string]*v4.Package{"pkg": {Id: "pkg", Name: "artifact"}},
				Environments: map[string]*v4.Environment_List{
					"pkg": {Environments: []*v4.Environment{{PackageDb: testcase.packageDB, RepositoryIds: testcase.repositoryIDs}}},
				},
				Repositories: map[string]*v4.Repository{
					"rhel-java": {Key: rheljava.RepositoryKey},
					"other":     {Key: "other-repository"},
				},
			}}
			components := componentsWithLayerMap(nil, report, nil)
			require.Len(t, components, 1)
			assert.Equal(t, testcase.wantSource, components[0].GetSource())
			assert.Equal(t, testcase.wantLocation, components[0].GetLocation())
		})
	}
}

func TestComponents(t *testing.T) {
	testcases := []struct {
		name     string
		dedupe   bool
		metadata *storage.ImageMetadata
		report   *v4.VulnerabilityReport
		expected []*storage.EmbeddedImageScanComponent
	}{
		{
			name: "basic no vulns",
			metadata: &storage.ImageMetadata{
				V1: &storage.V1Metadata{
					Digest: "some V1 digest",
					Layers: []*storage.ImageLayer{
						{
							Empty: true,
						},
						{
							Empty: true,
						},
						{
							Empty: true,
						},
						{
							Instruction: "RUN",
							Value:       "mv -fZ /tmp/ubi.repo /etc/yum.repos.d/ubi.repo || :",
						},
						{
							Instruction: "COPY",
							Value:       "--chmod=755 ./sleepforever.sh /sleepforever.sh # buildkit",
						},
						{
							Empty: true,
						},
					},
				},
				V2: &storage.V2Metadata{
					Digest: "some V2 digest",
				},
				LayerShas: []string{"layer1", "layer2"},
				DataSource: &storage.DataSource{
					Id:   "dataSourceID",
					Name: "dataSourceName",
				},
			},
			report: &v4.VulnerabilityReport{
				HashId: "hashID",
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"1": {
							Id:      "1",
							Name:    "glib2",
							Version: "2.68.4-14.el9",
						},
					},
					Distributions: map[string]*v4.Distribution{
						"1": {
							Id:        "1",
							Did:       "rhel",
							VersionId: "9",
						},
					},
					Environments: map[string]*v4.Environment_List{
						"1": {
							Environments: []*v4.Environment{
								{
									PackageDb:      "sqlite:var/lib/rpm",
									IntroducedIn:   "layer1",
									DistributionId: "1",
									RepositoryIds:  []string{"0"},
								},
							},
						},
					},
				},
			},
			expected: []*storage.EmbeddedImageScanComponent{
				{
					Name:     "glib2",
					Version:  "2.68.4-14.el9",
					Source:   storage.SourceType_OS,
					Location: "var/lib/rpm",
					HasLayerIndex: &storage.EmbeddedImageScanComponent_LayerIndex{
						LayerIndex: 3,
					},
				},
			},
		},
		{
			name: "layer mismatch, no layer indexes",
			metadata: &storage.ImageMetadata{
				V1: &storage.V1Metadata{
					Digest: "some V1 digest",
					Layers: []*storage.ImageLayer{
						{
							Empty: true,
						},
						{
							Empty: true,
						},
						{
							Empty: true,
						},
						{
							Instruction: "RUN",
							Value:       "mv -fZ /tmp/ubi.repo /etc/yum.repos.d/ubi.repo || :",
						},
						{
							Instruction: "COPY",
							Value:       "--chmod=755 ./sleepforever.sh /sleepforever.sh # buildkit",
						},
						{
							Empty: true,
						},
					},
				},
				V2: &storage.V2Metadata{
					Digest: "some V2 digest",
				},
				LayerShas: []string{"layer1", "layer2"},
				DataSource: &storage.DataSource{
					Id:   "dataSourceID",
					Name: "dataSourceName",
				},
			},
			report: &v4.VulnerabilityReport{
				HashId: "hashID",
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"1": {
							Id:      "1",
							Name:    "glib2",
							Version: "2.68.4-14.el9",
						},
					},
					Distributions: map[string]*v4.Distribution{
						"1": {
							Id:        "1",
							Did:       "rhel",
							VersionId: "9",
						},
					},
					Environments: map[string]*v4.Environment_List{
						"1": {
							Environments: []*v4.Environment{
								{
									PackageDb:      "sqlite:var/lib/rpm",
									IntroducedIn:   "some layer which does not exist in the image",
									DistributionId: "1",
									RepositoryIds:  []string{"0"},
								},
							},
						},
					},
				},
			},
			expected: []*storage.EmbeddedImageScanComponent{
				{
					Name:          "glib2",
					Version:       "2.68.4-14.el9",
					Source:        storage.SourceType_OS,
					Location:      "var/lib/rpm",
					HasLayerIndex: nil,
				},
			},
		},
		{
			name: "basic no vulns deprecated",
			metadata: &storage.ImageMetadata{
				V1: &storage.V1Metadata{
					Digest: "some V1 digest",
					Layers: []*storage.ImageLayer{
						{
							Empty: true,
						},
						{
							Empty: true,
						},
						{
							Empty: true,
						},
						{
							Instruction: "RUN",
							Value:       "mv -fZ /tmp/ubi.repo /etc/yum.repos.d/ubi.repo || :",
						},
						{
							Instruction: "COPY",
							Value:       "--chmod=755 ./sleepforever.sh /sleepforever.sh # buildkit",
						},
						{
							Empty: true,
						},
					},
				},
				V2: &storage.V2Metadata{
					Digest: "some V2 digest",
				},
				LayerShas: []string{"layer1", "layer2"},
				DataSource: &storage.DataSource{
					Id:   "dataSourceID",
					Name: "dataSourceName",
				},
			},
			report: &v4.VulnerabilityReport{
				HashId: "hashID",
				Contents: &v4.Contents{
					PackagesDEPRECATED: []*v4.Package{
						{
							Id:      "1",
							Name:    "glib2",
							Version: "2.68.4-14.el9",
						},
					},
					DistributionsDEPRECATED: []*v4.Distribution{
						{
							Id:        "1",
							Did:       "rhel",
							VersionId: "9",
						},
					},
					EnvironmentsDEPRECATED: map[string]*v4.Environment_List{
						"1": {
							Environments: []*v4.Environment{
								{
									PackageDb:      "sqlite:var/lib/rpm",
									IntroducedIn:   "layer1",
									DistributionId: "1",
									RepositoryIds:  []string{"0"},
								},
							},
						},
					},
				},
			},
			expected: []*storage.EmbeddedImageScanComponent{
				{
					Name:     "glib2",
					Version:  "2.68.4-14.el9",
					Source:   storage.SourceType_OS,
					Location: "var/lib/rpm",
					HasLayerIndex: &storage.EmbeddedImageScanComponent_LayerIndex{
						LayerIndex: 3,
					},
				},
			},
		},
		{
			name:   "RHCC source+binary+ancestry kept without dedupe feature flag",
			dedupe: false,
			metadata: &storage.ImageMetadata{
				V1: &storage.V1Metadata{Digest: "d"},
			},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"src-1": {
							Id:      "src-1",
							Name:    "ubi9/ubi-micro",
							Version: "1779858857",
							Kind:    "source",
						},
						"bin-1": {
							Id:      "bin-1",
							Name:    "ubi9/ubi-micro",
							Version: "1779858857",
							Kind:    "binary",
							Source:  &v4.Package{Id: "src-1", Name: "ubi9/ubi-micro", Kind: "source"},
						},
						"anc-1": {
							Id:      "anc-1",
							Name:    "ubi9/ubi-micro",
							Version: "1779858857",
							Kind:    "ancestry",
							Source:  &v4.Package{Id: "src-1", Name: "ubi9/ubi-micro", Kind: "source"},
						},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/labels.json"}}},
						"src-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/labels.json"}}},
						"anc-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/labels.json"}}},
					},
				},
			},
			expected: []*storage.EmbeddedImageScanComponent{
				{
					Name:     "ubi9/ubi-micro",
					Version:  "1779858857",
					Source:   storage.SourceType_OS,
					Location: "root/buildinfo/labels.json",
				},
				{
					Name:     "ubi9/ubi-micro",
					Version:  "1779858857",
					Source:   storage.SourceType_OS,
					Location: "root/buildinfo/labels.json",
				},
				{
					Name:     "ubi9/ubi-micro",
					Version:  "1779858857",
					Source:   storage.SourceType_OS,
					Location: "root/buildinfo/labels.json",
				},
			},
		},
		{
			name:   "RHCC source+binary+ancestry only keeps binary",
			dedupe: true,
			metadata: &storage.ImageMetadata{
				V1: &storage.V1Metadata{Digest: "d"},
			},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"src-1": {
							Id:      "src-1",
							Name:    "ubi9/ubi-micro",
							Version: "1779858857",
							Kind:    "source",
						},
						"bin-1": {
							Id:      "bin-1",
							Name:    "ubi9/ubi-micro",
							Version: "1779858857",
							Kind:    "binary",
							Source:  &v4.Package{Id: "src-1", Name: "ubi9/ubi-micro", Kind: "source"},
						},
						"anc-1": {
							Id:      "anc-1",
							Name:    "ubi9/ubi-micro",
							Version: "1779858857",
							Kind:    "ancestry",
							Source:  &v4.Package{Id: "src-1", Name: "ubi9/ubi-micro", Kind: "source"},
						},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/labels.json"}}},
						"src-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/labels.json"}}},
						"anc-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/labels.json"}}},
					},
				},
			},
			expected: []*storage.EmbeddedImageScanComponent{
				{
					Name:     "ubi9/ubi-micro",
					Version:  "1779858857",
					Source:   storage.SourceType_OS,
					Location: "root/buildinfo/labels.json",
				},
			},
		},
		{
			name:   "source with different name from binary is still filtered",
			dedupe: true,
			metadata: &storage.ImageMetadata{
				V1: &storage.V1Metadata{Digest: "d"},
			},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"src-1": {
							Id:      "src-1",
							Name:    "rhel-els-container",
							Version: "9.4-847",
							Kind:    "source",
						},
						"bin-1": {
							Id:      "bin-1",
							Name:    "rhel-els",
							Version: "9.4-847",
							Kind:    "binary",
							Source:  &v4.Package{Id: "src-1", Name: "rhel-els-container", Kind: "source"},
						},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/Dockerfile-rhel-els"}}},
						"src-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/Dockerfile-rhel-els"}}},
					},
				},
			},
			expected: []*storage.EmbeddedImageScanComponent{
				{
					Name:     "rhel-els",
					Version:  "9.4-847",
					Source:   storage.SourceType_OS,
					Location: "root/buildinfo/Dockerfile-rhel-els",
				},
			},
		},
		{
			name:   "source+ancestry without binary retains source",
			dedupe: true,
			metadata: &storage.ImageMetadata{
				V1: &storage.V1Metadata{Digest: "d"},
			},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"src-1": {
							Id:      "src-1",
							Name:    "ubi9/ubi-micro",
							Version: "1779858857",
							Kind:    "source",
						},
						"anc-1": {
							Id:      "anc-1",
							Name:    "ubi9/ubi-micro",
							Version: "1779858857",
							Kind:    "ancestry",
							Source:  &v4.Package{Id: "src-1", Name: "ubi9/ubi-micro", Kind: "source"},
						},
					},
					Environments: map[string]*v4.Environment_List{
						"src-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/labels.json"}}},
						"anc-1": {Environments: []*v4.Environment{{PackageDb: "root/buildinfo/labels.json"}}},
					},
				},
			},
			expected: []*storage.EmbeddedImageScanComponent{
				{
					Name:     "ubi9/ubi-micro",
					Version:  "1779858857",
					Source:   storage.SourceType_OS,
					Location: "root/buildinfo/labels.json",
				},
			},
		},
		{
			name:   "standalone source package not referenced by binary is kept",
			dedupe: true,
			metadata: &storage.ImageMetadata{
				V1: &storage.V1Metadata{Digest: "d"},
			},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"src-1": {
							Id:      "src-1",
							Name:    "standalone-src",
							Version: "1.0",
							Kind:    "source",
						},
					},
					Environments: map[string]*v4.Environment_List{
						"src-1": {Environments: []*v4.Environment{{PackageDb: "sqlite:var/lib/rpm"}}},
					},
				},
			},
			expected: []*storage.EmbeddedImageScanComponent{
				{
					Name:     "standalone-src",
					Version:  "1.0",
					Source:   storage.SourceType_OS,
					Location: "var/lib/rpm",
				},
			},
		},
	}
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			testutils.MustUpdateFeature(t, features.ScannerV4Dedupe, tc.dedupe)
			got := componentsWithLayerMap(tc.metadata, tc.report, clair.BuildSHAToIndexMap(tc.metadata))
			protoassert.SlicesEqual(t, tc.expected, got, fmt.Sprintf("expected: %+#v\ngot: %+#v", tc.expected, got))
		})
	}
}

func TestSetEPSS(t *testing.T) {
	testcases := []struct {
		name       string
		epssDetail *v4.VulnerabilityReport_Vulnerability_EPSS
		expected   *storage.EPSS
	}{
		{
			name: "EPSS OK",
			epssDetail: &v4.VulnerabilityReport_Vulnerability_EPSS{
				Date:         "test-date",
				ModelVersion: "test-model-version",
				Probability:  0.91963,
				Percentile:   0.99030,
			},
			expected: &storage.EPSS{EpssProbability: 0.91963, EpssPercentile: 0.99030},
		},
		{
			name: "EPSS really small",
			epssDetail: &v4.VulnerabilityReport_Vulnerability_EPSS{
				Date:         "test-date",
				ModelVersion: "test-model-version",
				Probability:  0.00042,
				Percentile:   0.003,
			},
			expected: &storage.EPSS{EpssProbability: 0.00042, EpssPercentile: 0.003},
		},
		{
			name: "EPSS 0 probability",
			epssDetail: &v4.VulnerabilityReport_Vulnerability_EPSS{
				Date:         "test-date",
				ModelVersion: "test-model-version",
				Probability:  0,
				Percentile:   0.003,
			},
			expected: &storage.EPSS{EpssProbability: 0, EpssPercentile: 0.003},
		},
		{
			name: "EPSS 0 percentile",
			epssDetail: &v4.VulnerabilityReport_Vulnerability_EPSS{
				Date:         "test-date",
				ModelVersion: "test-model-version",
				Probability:  0.000426,
				Percentile:   0,
			},
			expected: &storage.EPSS{EpssProbability: 0.000426, EpssPercentile: 0},
		},
		{
			name:       "EPSS nil input",
			epssDetail: nil,
			expected:   nil,
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.name, func(t *testing.T) {
			result := epss(testcase.epssDetail)
			if testcase.expected == nil {
				if result != nil {
					t.Errorf("expected nil, got %+v", result)
				}
				return
			}
			if result == nil {
				t.Errorf("expected %+v, got nil", testcase.expected)
				return
			}
			if result.GetEpssProbability() != testcase.expected.GetEpssProbability() || result.GetEpssPercentile() != testcase.expected.GetEpssPercentile() {
				t.Errorf("expected %+v, got %+v", testcase.expected, result)
			}
		})
	}
}

func TestExploit(t *testing.T) {
	testcases := map[string]struct {
		input    *v4.VulnerabilityReport_Vulnerability_CISAExploit
		expected *storage.Exploit
	}{
		"full exploit data": {
			input: &v4.VulnerabilityReport_Vulnerability_CISAExploit{
				CatalogVersion:             "2025.07.10",
				DateAdded:                  "2023-01-10",
				ShortDescription:           "Apache Log4j2 Remote Code Execution Vulnerability",
				RequiredAction:             "Apply updates per vendor instructions.",
				DueDate:                    "2023-02-01",
				KnownRansomwareCampaignUse: "Known",
			},
			expected: &storage.Exploit{
				DateAdded:                  "2023-01-10",
				ShortDescription:           "Apache Log4j2 Remote Code Execution Vulnerability",
				RequiredAction:             "Apply updates per vendor instructions.",
				DueDate:                    "2023-02-01",
				KnownRansomwareCampaignUse: "Known",
			},
		},
		"known ransomware": {
			input: &v4.VulnerabilityReport_Vulnerability_CISAExploit{
				CatalogVersion:             "2025.07.09",
				DateAdded:                  "2024-05-15",
				ShortDescription:           "Microsoft Exchange Server Privilege Escalation",
				RequiredAction:             "Apply mitigations per vendor advisory.",
				DueDate:                    "2024-06-05",
				KnownRansomwareCampaignUse: "Unknown",
			},
			expected: &storage.Exploit{
				DateAdded:                  "2024-05-15",
				ShortDescription:           "Microsoft Exchange Server Privilege Escalation",
				RequiredAction:             "Apply mitigations per vendor advisory.",
				DueDate:                    "2024-06-05",
				KnownRansomwareCampaignUse: "Unknown",
			},
		},
		"nil input": {
			input:    nil,
			expected: nil,
		},
	}

	for name, tc := range testcases {
		t.Run(name, func(t *testing.T) {
			result := exploit(tc.input)
			protoassert.Equal(t, tc.expected, result)
		})
	}
}

func TestSetScoresAndScoreVersions(t *testing.T) {
	testcases := []struct {
		name        string
		cvssMetrics []*v4.VulnerabilityReport_Vulnerability_CVSS
		expected    *storage.EmbeddedVulnerability
		wantErr     bool
	}{
		{
			name: "CVSS 3.1 and CVSS 2 from one data source",
			cvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
				{
					V3: &v4.VulnerabilityReport_Vulnerability_CVSS_V3{
						BaseScore: 8.2,
						Vector:    "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					},
					V2: &v4.VulnerabilityReport_Vulnerability_CVSS_V2{
						BaseScore: 6.4,
						Vector:    "AV:N/AC:M/Au:M/C:C/I:N/A:P",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
					Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
				},
			},
			expected: &storage.EmbeddedVulnerability{
				Cvss:         8.2,
				ScoreVersion: storage.EmbeddedVulnerability_V3,
				Link:         "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
				CvssV3: &storage.CVSSV3{
					Vector:              "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					ExploitabilityScore: 2.8,
					ImpactScore:         4.7,
					AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
					AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
					PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
					UserInteraction:     storage.CVSSV3_UI_NONE,
					Scope:               storage.CVSSV3_CHANGED,
					Confidentiality:     storage.CVSSV3_IMPACT_LOW,
					Integrity:           storage.CVSSV3_IMPACT_NONE,
					Availability:        storage.CVSSV3_IMPACT_HIGH,
					Score:               8.2,
					Severity:            storage.CVSSV3_HIGH,
				},
				CvssV2: &storage.CVSSV2{
					Vector:              "AV:N/AC:M/Au:M/C:C/I:N/A:P",
					AttackVector:        storage.CVSSV2_ATTACK_NETWORK,
					AccessComplexity:    storage.CVSSV2_ACCESS_MEDIUM,
					Authentication:      storage.CVSSV2_AUTH_MULTIPLE,
					Confidentiality:     storage.CVSSV2_IMPACT_COMPLETE,
					Integrity:           storage.CVSSV2_IMPACT_NONE,
					Availability:        storage.CVSSV2_IMPACT_PARTIAL,
					ExploitabilityScore: 5.5,
					ImpactScore:         7.8,
					Score:               6.4,
					Severity:            storage.CVSSV2_MEDIUM,
				},
				CvssMetrics: []*storage.CVSSScore{
					{
						CvssScore: &storage.CVSSScore_Cvssv3{
							Cvssv3: &storage.CVSSV3{
								Vector:              "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
								ExploitabilityScore: 2.8,
								ImpactScore:         4.7,
								AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
								AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
								PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
								UserInteraction:     storage.CVSSV3_UI_NONE,
								Scope:               storage.CVSSV3_CHANGED,
								Confidentiality:     storage.CVSSV3_IMPACT_LOW,
								Integrity:           storage.CVSSV3_IMPACT_NONE,
								Availability:        storage.CVSSV3_IMPACT_HIGH,
								Score:               8.2,
								Severity:            storage.CVSSV3_HIGH,
							},
						},
						Source: storage.Source_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
					},
				},
			},
		},
		{
			name: "CVSS 2 score differs from calculated",
			cvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
				{
					V2: &v4.VulnerabilityReport_Vulnerability_CVSS_V2{
						BaseScore: 1.2,
						Vector:    "AV:N/AC:M/Au:M/C:C/I:N/A:P",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
					Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
				},
			},
			expected: &storage.EmbeddedVulnerability{
				Link:         "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
				Cvss:         1.2,
				ScoreVersion: storage.EmbeddedVulnerability_V2,
				CvssV2: &storage.CVSSV2{
					Vector:              "AV:N/AC:M/Au:M/C:C/I:N/A:P",
					AttackVector:        storage.CVSSV2_ATTACK_NETWORK,
					AccessComplexity:    storage.CVSSV2_ACCESS_MEDIUM,
					Authentication:      storage.CVSSV2_AUTH_MULTIPLE,
					Confidentiality:     storage.CVSSV2_IMPACT_COMPLETE,
					Integrity:           storage.CVSSV2_IMPACT_NONE,
					Availability:        storage.CVSSV2_IMPACT_PARTIAL,
					ExploitabilityScore: 5.5,
					ImpactScore:         7.8,
					Score:               1.2,
					Severity:            storage.CVSSV2_LOW,
				},
				CvssMetrics: []*storage.CVSSScore{
					{
						CvssScore: &storage.CVSSScore_Cvssv2{
							Cvssv2: &storage.CVSSV2{
								Vector:              "AV:N/AC:M/Au:M/C:C/I:N/A:P",
								AttackVector:        storage.CVSSV2_ATTACK_NETWORK,
								AccessComplexity:    storage.CVSSV2_ACCESS_MEDIUM,
								Authentication:      storage.CVSSV2_AUTH_MULTIPLE,
								Confidentiality:     storage.CVSSV2_IMPACT_COMPLETE,
								Integrity:           storage.CVSSV2_IMPACT_NONE,
								Availability:        storage.CVSSV2_IMPACT_PARTIAL,
								ExploitabilityScore: 5.5,
								ImpactScore:         7.8,
								Score:               1.2,
								Severity:            storage.CVSSV2_LOW,
							},
						},
						Source: storage.Source_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
					},
				},
			},
		},
		{
			name: "CVSS 3.1 score differs from calculated",
			cvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
				{
					V3: &v4.VulnerabilityReport_Vulnerability_CVSS_V3{
						BaseScore: 4.0,
						Vector:    "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
					Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
				},
			},
			expected: &storage.EmbeddedVulnerability{
				Cvss:         4.0,
				ScoreVersion: storage.EmbeddedVulnerability_V3,
				Link:         "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
				CvssV3: &storage.CVSSV3{
					Vector:              "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					ExploitabilityScore: 2.8,
					ImpactScore:         4.7,
					AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
					AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
					PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
					UserInteraction:     storage.CVSSV3_UI_NONE,
					Scope:               storage.CVSSV3_CHANGED,
					Confidentiality:     storage.CVSSV3_IMPACT_LOW,
					Integrity:           storage.CVSSV3_IMPACT_NONE,
					Availability:        storage.CVSSV3_IMPACT_HIGH,
					Score:               4.0,
					Severity:            storage.CVSSV3_MEDIUM,
				},
				CvssMetrics: []*storage.CVSSScore{
					{
						CvssScore: &storage.CVSSScore_Cvssv3{
							Cvssv3: &storage.CVSSV3{
								Vector:              "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
								ExploitabilityScore: 2.8,
								ImpactScore:         4.7,
								AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
								AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
								PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
								UserInteraction:     storage.CVSSV3_UI_NONE,
								Scope:               storage.CVSSV3_CHANGED,
								Confidentiality:     storage.CVSSV3_IMPACT_LOW,
								Integrity:           storage.CVSSV3_IMPACT_NONE,
								Availability:        storage.CVSSV3_IMPACT_HIGH,
								Score:               4.0,
								Severity:            storage.CVSSV3_MEDIUM,
							},
						},
						Source: storage.Source_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
					},
				},
			},
		},
		{
			name: "Both CVSS 3.1 and CVSS 2",
			cvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
				{
					V3: &v4.VulnerabilityReport_Vulnerability_CVSS_V3{
						BaseScore: 8.2,
						Vector:    "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_RED_HAT,
					Url:    "https://access.redhat.com/security/cve/CVE-1234-567",
				},
				{
					V2: &v4.VulnerabilityReport_Vulnerability_CVSS_V2{
						BaseScore: 6.4,
						Vector:    "AV:N/AC:M/Au:M/C:C/I:N/A:P",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
					Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
				},
			},
			expected: &storage.EmbeddedVulnerability{
				Cvss:         8.2,
				ScoreVersion: storage.EmbeddedVulnerability_V3,
				Link:         "https://access.redhat.com/security/cve/CVE-1234-567",
				CvssV3: &storage.CVSSV3{
					Vector:              "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					ExploitabilityScore: 2.8,
					ImpactScore:         4.7,
					AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
					AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
					PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
					UserInteraction:     storage.CVSSV3_UI_NONE,
					Scope:               storage.CVSSV3_CHANGED,
					Confidentiality:     storage.CVSSV3_IMPACT_LOW,
					Integrity:           storage.CVSSV3_IMPACT_NONE,
					Availability:        storage.CVSSV3_IMPACT_HIGH,
					Score:               8.2,
					Severity:            storage.CVSSV3_HIGH,
				},
				CvssMetrics: []*storage.CVSSScore{
					{
						CvssScore: &storage.CVSSScore_Cvssv3{
							Cvssv3: &storage.CVSSV3{
								Vector:              "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
								ExploitabilityScore: 2.8,
								ImpactScore:         4.7,
								AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
								AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
								PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
								UserInteraction:     storage.CVSSV3_UI_NONE,
								Scope:               storage.CVSSV3_CHANGED,
								Confidentiality:     storage.CVSSV3_IMPACT_LOW,
								Integrity:           storage.CVSSV3_IMPACT_NONE,
								Availability:        storage.CVSSV3_IMPACT_HIGH,
								Score:               8.2,
								Severity:            storage.CVSSV3_HIGH,
							},
						},
						Source: storage.Source_SOURCE_RED_HAT,
						Url:    "https://access.redhat.com/security/cve/CVE-1234-567",
					},
					{
						CvssScore: &storage.CVSSScore_Cvssv2{
							Cvssv2: &storage.CVSSV2{
								Vector:              "AV:N/AC:M/Au:M/C:C/I:N/A:P",
								AttackVector:        storage.CVSSV2_ATTACK_NETWORK,
								AccessComplexity:    storage.CVSSV2_ACCESS_MEDIUM,
								Authentication:      storage.CVSSV2_AUTH_MULTIPLE,
								Confidentiality:     storage.CVSSV2_IMPACT_COMPLETE,
								Integrity:           storage.CVSSV2_IMPACT_NONE,
								Availability:        storage.CVSSV2_IMPACT_PARTIAL,
								ExploitabilityScore: 5.5,
								ImpactScore:         7.8,
								Score:               6.4,
								Severity:            storage.CVSSV2_MEDIUM,
							},
						},
						Source: storage.Source_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
					},
				},
			},
		},
		{
			name: "CVSS 2 parse error",
			cvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
				{
					V3: &v4.VulnerabilityReport_Vulnerability_CVSS_V3{
						BaseScore: 8.2,
						Vector:    "CVSS:2.0/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:Q",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_RED_HAT,
					Url:    "https://access.redhat.com/security/cve/CVE-1234-567",
				},
			},
			wantErr: true,
		},
		{
			name: "CVSS 3.1 parse error",
			cvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
				{
					V3: &v4.VulnerabilityReport_Vulnerability_CVSS_V3{
						BaseScore: 8.2,
						Vector:    "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:Q",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_RED_HAT,
					Url:    "https://access.redhat.com/security/cve/CVE-1234-567",
				},
			},
			wantErr: true,
		},
		{
			name: "CVSS 2 only",
			cvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
				{
					V2: &v4.VulnerabilityReport_Vulnerability_CVSS_V2{
						BaseScore: 6.4,
						Vector:    "AV:N/AC:M/Au:M/C:C/I:N/A:P",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_OSV,
					Url:    "https://osv.dev/vulnerability/CVE-1234-567",
				},
			},
			expected: &storage.EmbeddedVulnerability{
				Cvss:         6.4,
				ScoreVersion: storage.EmbeddedVulnerability_V2,
				Link:         "https://osv.dev/vulnerability/CVE-1234-567",
				CvssV2: &storage.CVSSV2{
					Vector:              "AV:N/AC:M/Au:M/C:C/I:N/A:P",
					AttackVector:        storage.CVSSV2_ATTACK_NETWORK,
					AccessComplexity:    storage.CVSSV2_ACCESS_MEDIUM,
					Authentication:      storage.CVSSV2_AUTH_MULTIPLE,
					Confidentiality:     storage.CVSSV2_IMPACT_COMPLETE,
					Integrity:           storage.CVSSV2_IMPACT_NONE,
					Availability:        storage.CVSSV2_IMPACT_PARTIAL,
					ExploitabilityScore: 5.5,
					ImpactScore:         7.8,
					Score:               6.4,
					Severity:            storage.CVSSV2_MEDIUM,
				},
				CvssMetrics: []*storage.CVSSScore{
					{
						CvssScore: &storage.CVSSScore_Cvssv2{
							Cvssv2: &storage.CVSSV2{
								Vector:              "AV:N/AC:M/Au:M/C:C/I:N/A:P",
								AttackVector:        storage.CVSSV2_ATTACK_NETWORK,
								AccessComplexity:    storage.CVSSV2_ACCESS_MEDIUM,
								Authentication:      storage.CVSSV2_AUTH_MULTIPLE,
								Confidentiality:     storage.CVSSV2_IMPACT_COMPLETE,
								Integrity:           storage.CVSSV2_IMPACT_NONE,
								Availability:        storage.CVSSV2_IMPACT_PARTIAL,
								ExploitabilityScore: 5.5,
								ImpactScore:         7.8,
								Score:               6.4,
								Severity:            storage.CVSSV2_MEDIUM,
							},
						},
						Source: storage.Source_SOURCE_OSV,
						Url:    "https://osv.dev/vulnerability/CVE-1234-567",
					},
				},
			},
		},
		{
			name: "CVSS 3.0 only",
			cvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
				{
					V3: &v4.VulnerabilityReport_Vulnerability_CVSS_V3{
						BaseScore: 8.2,
						Vector:    "CVSS:3.0/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_RED_HAT,
					Url:    "https://access.redhat.com/security/cve/CVE-1234-567",
				},
				{
					V3: &v4.VulnerabilityReport_Vulnerability_CVSS_V3{
						BaseScore: 5.0,
						Vector:    "CVSS:3.0/AV:N/AC:L/PR:L/UI:N/S:U/C:N/I:L/A:N",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
					Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
				},
			},
			expected: &storage.EmbeddedVulnerability{
				Cvss:         8.2,
				ScoreVersion: storage.EmbeddedVulnerability_V3,
				Link:         "https://access.redhat.com/security/cve/CVE-1234-567",
				CvssV3: &storage.CVSSV3{
					Vector:              "CVSS:3.0/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					ExploitabilityScore: 2.8,
					ImpactScore:         4.7,
					AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
					AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
					PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
					UserInteraction:     storage.CVSSV3_UI_NONE,
					Scope:               storage.CVSSV3_CHANGED,
					Confidentiality:     storage.CVSSV3_IMPACT_LOW,
					Integrity:           storage.CVSSV3_IMPACT_NONE,
					Availability:        storage.CVSSV3_IMPACT_HIGH,
					Score:               8.2,
					Severity:            storage.CVSSV3_HIGH,
				},
				CvssMetrics: []*storage.CVSSScore{
					{
						CvssScore: &storage.CVSSScore_Cvssv3{
							Cvssv3: &storage.CVSSV3{
								Vector:              "CVSS:3.0/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
								ExploitabilityScore: 2.8,
								ImpactScore:         4.7,
								AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
								AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
								PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
								UserInteraction:     storage.CVSSV3_UI_NONE,
								Scope:               storage.CVSSV3_CHANGED,
								Confidentiality:     storage.CVSSV3_IMPACT_LOW,
								Integrity:           storage.CVSSV3_IMPACT_NONE,
								Availability:        storage.CVSSV3_IMPACT_HIGH,
								Score:               8.2,
								Severity:            storage.CVSSV3_HIGH,
							},
						},
						Source: storage.Source_SOURCE_RED_HAT,
						Url:    "https://access.redhat.com/security/cve/CVE-1234-567",
					},
					{
						CvssScore: &storage.CVSSScore_Cvssv3{
							Cvssv3: &storage.CVSSV3{
								Vector:              "CVSS:3.0/AV:N/AC:L/PR:L/UI:N/S:U/C:N/I:L/A:N",
								ExploitabilityScore: 2.8,
								ImpactScore:         1.4,
								AttackVector:        storage.CVSSV3_ATTACK_NETWORK,
								AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
								PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_LOW,
								UserInteraction:     storage.CVSSV3_UI_NONE,
								Scope:               storage.CVSSV3_UNCHANGED,
								Confidentiality:     storage.CVSSV3_IMPACT_NONE,
								Integrity:           storage.CVSSV3_IMPACT_LOW,
								Availability:        storage.CVSSV3_IMPACT_NONE,
								Score:               5.0,
								Severity:            storage.CVSSV3_MEDIUM,
							},
						},
						Source: storage.Source_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
					},
				},
			},
		},
		{
			name: "CVSS 3.1 only",
			cvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
				{
					V3: &v4.VulnerabilityReport_Vulnerability_CVSS_V3{
						BaseScore: 8.2,
						Vector:    "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_OSV,
					Url:    "https://osv.dev/vulnerability/CVE-1234-567",
				},
				{
					V3: &v4.VulnerabilityReport_Vulnerability_CVSS_V3{
						BaseScore: 5.0,
						Vector:    "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:N/I:L/A:N",
					},
					Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
					Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
				},
			},
			expected: &storage.EmbeddedVulnerability{
				Cvss:         8.2,
				ScoreVersion: storage.EmbeddedVulnerability_V3,
				Link:         "https://osv.dev/vulnerability/CVE-1234-567",
				CvssV3: &storage.CVSSV3{
					Vector:              "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
					ExploitabilityScore: 2.8,
					ImpactScore:         4.7,
					AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
					AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
					PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
					UserInteraction:     storage.CVSSV3_UI_NONE,
					Scope:               storage.CVSSV3_CHANGED,
					Confidentiality:     storage.CVSSV3_IMPACT_LOW,
					Integrity:           storage.CVSSV3_IMPACT_NONE,
					Availability:        storage.CVSSV3_IMPACT_HIGH,
					Score:               8.2,
					Severity:            storage.CVSSV3_HIGH,
				},
				CvssMetrics: []*storage.CVSSScore{
					{
						CvssScore: &storage.CVSSScore_Cvssv3{
							Cvssv3: &storage.CVSSV3{
								Vector:              "CVSS:3.1/AV:A/AC:L/PR:N/UI:N/S:C/C:L/I:N/A:H",
								ExploitabilityScore: 2.8,
								ImpactScore:         4.7,
								AttackVector:        storage.CVSSV3_ATTACK_ADJACENT,
								AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
								PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_NONE,
								UserInteraction:     storage.CVSSV3_UI_NONE,
								Scope:               storage.CVSSV3_CHANGED,
								Confidentiality:     storage.CVSSV3_IMPACT_LOW,
								Integrity:           storage.CVSSV3_IMPACT_NONE,
								Availability:        storage.CVSSV3_IMPACT_HIGH,
								Score:               8.2,
								Severity:            storage.CVSSV3_HIGH,
							},
						},
						Source: storage.Source_SOURCE_OSV, // Updated to match the correct source
						Url:    "https://osv.dev/vulnerability/CVE-1234-567",
					},
					{
						CvssScore: &storage.CVSSScore_Cvssv3{
							Cvssv3: &storage.CVSSV3{
								Vector:              "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:N/I:L/A:N",
								ExploitabilityScore: 2.8,
								ImpactScore:         1.4,
								AttackVector:        storage.CVSSV3_ATTACK_NETWORK,
								AttackComplexity:    storage.CVSSV3_COMPLEXITY_LOW,
								PrivilegesRequired:  storage.CVSSV3_PRIVILEGE_LOW,
								UserInteraction:     storage.CVSSV3_UI_NONE,
								Scope:               storage.CVSSV3_UNCHANGED,
								Confidentiality:     storage.CVSSV3_IMPACT_NONE,
								Integrity:           storage.CVSSV3_IMPACT_LOW,
								Availability:        storage.CVSSV3_IMPACT_NONE,
								Score:               5.0,
								Severity:            storage.CVSSV3_MEDIUM,
							},
						},
						Source: storage.Source_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-1234-567",
					},
				},
			},
		}}
	for _, testcase := range testcases {
		t.Run(testcase.name, func(t *testing.T) {
			vuln := &storage.EmbeddedVulnerability{}
			err := setScoresAndScoreVersions(vuln, testcase.cvssMetrics)
			if testcase.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			protoassert.Equal(t, testcase.expected, vuln)
		})
	}
}

func TestMaybeOverwriteSeverity(t *testing.T) {
	testcases := []struct {
		name     string
		vuln     *storage.EmbeddedVulnerability
		expected storage.VulnerabilitySeverity
	}{
		{
			name:     "low no overwrite",
			expected: storage.VulnerabilitySeverity_LOW_VULNERABILITY_SEVERITY,
			vuln: &storage.EmbeddedVulnerability{
				Severity: storage.VulnerabilitySeverity_LOW_VULNERABILITY_SEVERITY,
				CvssV3: &storage.CVSSV3{
					Severity: storage.CVSSV3_MEDIUM,
				},
				CvssV2: &storage.CVSSV2{
					Severity: storage.CVSSV2_HIGH,
				},
			},
		},
		{
			name:     "moderate no overwrite",
			expected: storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY,
			vuln: &storage.EmbeddedVulnerability{
				Severity: storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY,
				CvssV3: &storage.CVSSV3{
					Severity: storage.CVSSV3_MEDIUM,
				},
				CvssV2: &storage.CVSSV2{
					Severity: storage.CVSSV2_HIGH,
				},
			},
		},
		{
			name:     "important no overwrite",
			expected: storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
			vuln: &storage.EmbeddedVulnerability{
				Severity: storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
				CvssV3: &storage.CVSSV3{
					Severity: storage.CVSSV3_MEDIUM,
				},
				CvssV2: &storage.CVSSV2{
					Severity: storage.CVSSV2_HIGH,
				},
			},
		},
		{
			name:     "critical no overwrite",
			expected: storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY,
			vuln: &storage.EmbeddedVulnerability{
				Severity: storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY,
				CvssV3: &storage.CVSSV3{
					Severity: storage.CVSSV3_MEDIUM,
				},
				CvssV2: &storage.CVSSV2{
					Severity: storage.CVSSV2_HIGH,
				},
			},
		},
		{
			name:     "CVSSv3 overwrite",
			expected: storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY,
			vuln: &storage.EmbeddedVulnerability{
				Severity: storage.VulnerabilitySeverity_UNKNOWN_VULNERABILITY_SEVERITY,
				CvssV3: &storage.CVSSV3{
					Severity: storage.CVSSV3_MEDIUM,
				},
				CvssV2: &storage.CVSSV2{
					Severity: storage.CVSSV2_HIGH,
				},
			},
		},
		{
			name:     "CVSSv2 overwrite",
			expected: storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
			vuln: &storage.EmbeddedVulnerability{
				Severity: storage.VulnerabilitySeverity_UNKNOWN_VULNERABILITY_SEVERITY,
				CvssV2: &storage.CVSSV2{
					Severity: storage.CVSSV2_HIGH,
				},
			},
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.name, func(t *testing.T) {
			maybeOverwriteSeverity(testcase.vuln)
			assert.Equal(t, testcase.expected, testcase.vuln.GetSeverity())
		})
	}
}

func TestParsePackageDB(t *testing.T) {
	testcases := []struct {
		packageDB          string
		expectedSourceType storage.SourceType
		expectedLocation   string
	}{
		{
			packageDB:          "var/lib/dpkg/status",
			expectedSourceType: storage.SourceType_OS,
			expectedLocation:   "var/lib/dpkg/status",
		},
		{
			packageDB:          "sqlite:var/lib/rpm/rpmdb.sqlite",
			expectedSourceType: storage.SourceType_OS,
			expectedLocation:   "var/lib/rpm/rpmdb.sqlite",
		},
		{
			packageDB:          "go:usr/local/bin/scanner",
			expectedSourceType: storage.SourceType_GO,
			expectedLocation:   "usr/local/bin/scanner",
		},
		{
			packageDB:          "file:pkg.jar",
			expectedSourceType: storage.SourceType_JAVA,
			expectedLocation:   "pkg.jar",
		},
		{
			packageDB:          "jar:pkg.jar",
			expectedSourceType: storage.SourceType_JAVA,
			expectedLocation:   "pkg.jar",
		},
		{
			packageDB:          "maven:pkg.jar",
			expectedSourceType: storage.SourceType_JAVA,
			expectedLocation:   "pkg.jar",
		},
		{
			packageDB:          "nodejs:package.json",
			expectedSourceType: storage.SourceType_NODEJS,
			expectedLocation:   "package.json",
		},
		{
			packageDB:          "python:hello/.egg-info",
			expectedSourceType: storage.SourceType_PYTHON,
			expectedLocation:   "hello/.egg-info",
		},
		{
			packageDB:          "ruby:opt/specifications/howdy.gemspec",
			expectedSourceType: storage.SourceType_RUBY,
			expectedLocation:   "opt/specifications/howdy.gemspec",
		},
		{
			packageDB:          "h:e:llo",
			expectedSourceType: storage.SourceType_OS,
			expectedLocation:   "h:e:llo",
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.packageDB, func(t *testing.T) {
			source, location := ParsePackageDB(testcase.packageDB)
			assert.Equal(t, testcase.expectedSourceType, source)
			assert.Equal(t, testcase.expectedLocation, location)
		})
	}
}

func TestOS(t *testing.T) {
	testcases := []struct {
		expected string
		report   *v4.VulnerabilityReport
	}{
		{
			expected: "rhel:9",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"-1": {
							Did:       "rhel",
							VersionId: "9",
							Version:   "9",
						},
					},
				},
			},
		},
		{
			expected: "ubuntu:22.04",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"0": {
							Did:       "ubuntu",
							VersionId: "22.04",
							Version:   "22.04 (Jammy)",
						},
					},
				},
			},
		},
		{
			expected: "debian:12",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"1": {
							Did:       "debian",
							VersionId: "12",
							Version:   "12 (bookworm)",
						},
					},
				},
			},
		},
		{
			expected: "alpine:3.18",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"3": {
							Did:       "alpine",
							VersionId: "3.18",
							Version:   "3.18",
						},
					},
				},
			},
		},
		{
			expected: "unknown",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"4": {
							Did:       "alpine",
							VersionId: "3.18",
							Version:   "3.18",
						},
						"idk": {
							Did: "idk",
						},
					},
				},
			},
		},
		{
			expected: "rhel:10",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					DistributionsDEPRECATED: []*v4.Distribution{
						{
							Did:       "rhel",
							VersionId: "10",
							Version:   "10",
						},
					},
				},
			},
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.expected, func(t *testing.T) {
			name := os(testcase.report)
			assert.Equal(t, testcase.expected, name)
		})
	}
}

func TestEnvOS(t *testing.T) {
	testcases := []struct {
		expected string
		env      *v4.Environment
		report   *v4.VulnerabilityReport
	}{
		{
			expected: "",
			env:      nil,
			report:   nil,
		},
		{
			expected: "",
			env:      &v4.Environment{DistributionId: "-1"},
			report:   nil,
		},
		{
			expected: "",
			env:      nil,
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"-1": {
							Did:       "rhel",
							VersionId: "9",
						},
					},
				},
			},
		},
		{
			expected: "",
			env:      &v4.Environment{DistributionId: "noexist"},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"-1": {
							Did:       "rhel",
							VersionId: "9",
						},
					},
				},
			},
		},
		{
			expected: "",
			env:      &v4.Environment{DistributionId: "-1"},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"-1": {
							Did: "rhel",
							// VersionId missing
						},
					},
				},
			},
		},
		{
			expected: "",
			env:      &v4.Environment{DistributionId: "-1"},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"-1": {
							// Did missing
							VersionId: "9",
						},
					},
				},
			},
		},
		{
			expected: "ubuntu:22.04",
			env:      &v4.Environment{DistributionId: "0"},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"0": {
							Did:       "ubuntu",
							VersionId: "22.04",
						},
					},
				},
			},
		},
		{
			expected: "alpine:3.18",
			env:      &v4.Environment{DistributionId: "4"},
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Distributions: map[string]*v4.Distribution{
						"4": {
							Did:       "alpine",
							VersionId: "3.18",
						},
						"idk": {
							Did: "idk",
						},
					},
				},
			},
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.expected, func(t *testing.T) {
			name := envOS(testcase.env, testcase.report)
			assert.Equal(t, testcase.expected, name)
		})
	}
}

func TestComponentVersionUnavailableNoteString(t *testing.T) {
	assert.Equal(t, "COMPONENT_VERSION_UNAVAILABLE", storage.ImageScan_COMPONENT_VERSION_UNAVAILABLE.String())
}

func TestNotes(t *testing.T) {
	testcases := []struct {
		os       string
		report   *v4.VulnerabilityReport
		expected []storage.ImageScan_Note
	}{
		{
			os: "unknown",
			report: &v4.VulnerabilityReport{
				Notes: []v4.VulnerabilityReport_Note{v4.VulnerabilityReport_NOTE_OS_UNKNOWN},
			},
			expected: []storage.ImageScan_Note{storage.ImageScan_OS_UNAVAILABLE, storage.ImageScan_PARTIAL_SCAN_DATA},
		},
		{
			os: "debian:8",
			report: &v4.VulnerabilityReport{
				Notes: []v4.VulnerabilityReport_Note{v4.VulnerabilityReport_NOTE_OS_UNSUPPORTED},
			},
			expected: []storage.ImageScan_Note{storage.ImageScan_OS_CVES_UNAVAILABLE, storage.ImageScan_PARTIAL_SCAN_DATA},
		},
		{
			os:       "rhel:9",
			report:   &v4.VulnerabilityReport{},
			expected: []storage.ImageScan_Note{},
		},
		{
			os: "go-devel",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"main": {Id: "main", Name: "github.com/grafana/grafana", Version: "(devel)"},
						"dep":  {Id: "dep", Name: "google.golang.org/protobuf", Version: "v1.36.12"},
					},
					Environments: map[string]*v4.Environment_List{
						"main": {Environments: []*v4.Environment{{PackageDb: "go:usr/bin/grafana"}}},
						"dep":  {Environments: []*v4.Environment{{PackageDb: "go:usr/bin/grafana"}}},
					},
				},
			},
			expected: []storage.ImageScan_Note{
				storage.ImageScan_COMPONENT_VERSION_UNAVAILABLE,
				storage.ImageScan_PARTIAL_SCAN_DATA,
			},
		},
		{
			os: "go-empty-version",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"main": {Id: "main", Name: "example.com/app", Version: "  "},
					},
					Environments: map[string]*v4.Environment_List{
						"main": {Environments: []*v4.Environment{{PackageDb: "go:usr/bin/app"}}},
					},
				},
			},
			expected: []storage.ImageScan_Note{
				storage.ImageScan_COMPONENT_VERSION_UNAVAILABLE,
				storage.ImageScan_PARTIAL_SCAN_DATA,
			},
		},
		{
			os: "go-pseudo-version",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"dep": {Id: "dep", Name: "example.com/mod", Version: "v0.0.0-20240101120000-abcdefabcdef"},
					},
					Environments: map[string]*v4.Environment_List{
						"dep": {Environments: []*v4.Environment{{PackageDb: "go:usr/bin/app"}}},
					},
				},
			},
			expected: []storage.ImageScan_Note{},
		},
		{
			os: "non-go-devel",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"rpm": {Id: "rpm", Name: "bash", Version: "(devel)"},
					},
					Environments: map[string]*v4.Environment_List{
						"rpm": {Environments: []*v4.Environment{{PackageDb: "sqlite:var/lib/rpm/rpmdb.sqlite"}}},
					},
				},
			},
			expected: []storage.ImageScan_Note{},
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.os, func(t *testing.T) {
			notes := notes(testcase.report)
			assert.ElementsMatch(t, testcase.expected, notes)
		})
	}
}

func TestFilterRedHatLayerVulnerabilities(t *testing.T) {
	layers := map[string]int32{
		"base": 0, "rh-base": 1, "middle": 2, "rh-top": 3, "user": 4,
	}
	newReport := func() *v4.VulnerabilityReport {
		packages := map[string]*v4.Package{}
		environments := map[string]*v4.Environment_List{}
		pkgVulns := map[string]*v4.StringList{}
		for layer := range layers {
			packages[layer] = &v4.Package{Id: layer, Kind: "binary"}
			environments[layer] = &v4.Environment_List{Environments: []*v4.Environment{{IntroducedIn: layer}}}
			pkgVulns[layer] = &v4.StringList{Values: []string{"osv", "redhat"}}
		}
		// These layers have only OSV findings.
		pkgVulns["base"] = &v4.StringList{Values: []string{"osv"}}
		pkgVulns["middle"] = &v4.StringList{Values: []string{"osv"}}
		for _, layer := range []string{"rh-base", "rh-top"} {
			id := layer + "-ancestry"
			packages[id] = &v4.Package{Id: id, Kind: "ancestry"}
			environments[id] = &v4.Environment_List{Environments: []*v4.Environment{{IntroducedIn: layer, RepositoryIds: []string{"rhcc"}}}}
		}
		return &v4.VulnerabilityReport{
			Contents: &v4.Contents{
				Packages:     packages,
				Repositories: map[string]*v4.Repository{"rhcc": {Key: "rhcc-container-repository"}},
				Environments: environments,
			},
			Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
				"osv": {Updater: "osv/go"}, "redhat": {Updater: "rhel-vex"},
			},
			PackageVulnerabilities: pkgVulns,
		}
	}

	tests := map[string]struct {
		prepare  func(*v4.VulnerabilityReport)
		indices  map[string]int32
		filtered []string
	}{
		"unmarked layer between Red Hat markers needs no VEX assertion": {
			indices: layers, filtered: []string{"base", "rh-base", "middle", "rh-top"},
		},
		"single marker includes every lower layer": {
			prepare: func(r *v4.VulnerabilityReport) { delete(r.GetContents().GetEnvironments(), "rh-top-ancestry") },
			indices: layers, filtered: []string{"base", "rh-base"},
		},
		"RHCC-marked binary above ancestry does not extend boundary": {
			prepare: func(r *v4.VulnerabilityReport) { r.Contents.Packages["rh-top-ancestry"].Kind = "binary" },
			indices: layers, filtered: []string{"base", "rh-base"},
		},
		"RHCC-marked binaries without ancestry leave findings alone": {
			prepare: func(r *v4.VulnerabilityReport) {
				r.Contents.Packages["rh-base-ancestry"].Kind = "binary"
				r.Contents.Packages["rh-top-ancestry"].Kind = "binary"
			},
			indices: layers,
		},
		"top marker includes unmarked lower layers": {
			prepare: func(r *v4.VulnerabilityReport) { delete(r.GetContents().GetEnvironments(), "rh-base-ancestry") },
			indices: layers, filtered: []string{"base", "rh-base", "middle", "rh-top"},
		},
		"marker in layer zero": {
			prepare: func(r *v4.VulnerabilityReport) {
				delete(r.GetContents().GetEnvironments(), "rh-top-ancestry")
				r.Contents.Environments["rh-base-ancestry"].Environments[0].IntroducedIn = "base"
			},
			indices: layers, filtered: []string{"base"},
		},
		"legacy Gold Repository marker uses RHCC key": {
			prepare: func(r *v4.VulnerabilityReport) {
				r.Contents.Repositories["rhcc"] = &v4.Repository{
					Name: "Red Hat Container Catalog",
					Uri:  "https://catalog.redhat.com/software/containers/explore",
					Key:  "rhcc-container-repository",
				}
			},
			indices: layers, filtered: []string{"base", "rh-base", "middle", "rh-top"},
		},
		"no Red Hat marker leaves findings alone": {
			prepare: func(r *v4.VulnerabilityReport) {
				delete(r.GetContents().GetEnvironments(), "rh-base-ancestry")
				delete(r.GetContents().GetEnvironments(), "rh-top-ancestry")
			},
			indices: layers,
		},
		"orphaned environments do not mark Red Hat layers": {
			prepare: func(r *v4.VulnerabilityReport) {
				delete(r.GetContents().GetPackages(), "rh-base-ancestry")
				delete(r.GetContents().GetPackages(), "rh-top-ancestry")
			},
			indices: layers,
		},
		"deprecated environments retain the boundary": {
			prepare: func(r *v4.VulnerabilityReport) {
				for _, pkg := range r.GetContents().GetPackages() {
					r.Contents.PackagesDEPRECATED = append(r.Contents.PackagesDEPRECATED, pkg)
				}
				r.Contents.Packages = nil
				r.Contents.EnvironmentsDEPRECATED = r.GetContents().GetEnvironments()
				r.Contents.Environments = nil
			},
			indices: layers, filtered: []string{"base", "rh-base", "middle", "rh-top"},
		},
		"SBOM without image layer order leaves findings alone": {
			indices: nil,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			report := newReport()
			if tc.prepare != nil {
				tc.prepare(report)
			}
			filterRedHatLayerVulnerabilities(report, tc.indices)
			filtered := make(map[string]bool)
			for _, layer := range tc.filtered {
				filtered[layer] = true
			}
			for layer := range layers {
				want := []string{"osv", "redhat"}
				if layer == "base" || layer == "middle" {
					want = []string{"osv"}
				}
				if filtered[layer] {
					want = []string{"redhat"}
					if layer == "base" || layer == "middle" {
						want = nil
					}
				}
				assert.Equal(t, want, report.GetPackageVulnerabilities()[layer].GetValues(), "layer %s", layer)
				if want == nil {
					assert.NotContains(t, report.GetPackageVulnerabilities(), layer)
				}
			}
		})
	}
}

func TestImageScanRedHatLayerFlag(t *testing.T) {
	newReport := func() *v4.VulnerabilityReport {
		return &v4.VulnerabilityReport{
			Contents: &v4.Contents{
				Packages: map[string]*v4.Package{
					"marker":  {Kind: "ancestry"},
					"package": {Kind: "binary"},
				},
				Repositories: map[string]*v4.Repository{"rhcc": {Key: "rhcc-container-repository"}},
				Environments: map[string]*v4.Environment_List{
					"marker":  {Environments: []*v4.Environment{{IntroducedIn: "layer", RepositoryIds: []string{"rhcc"}}}},
					"package": {Environments: []*v4.Environment{{IntroducedIn: "layer"}}},
				},
			},
			Vulnerabilities:        map[string]*v4.VulnerabilityReport_Vulnerability{"osv": {Updater: "osv/go"}},
			PackageVulnerabilities: map[string]*v4.StringList{"package": {Values: []string{"osv"}}},
		}
	}
	metadata := &storage.ImageMetadata{
		V1:        &storage.V1Metadata{Layers: []*storage.ImageLayer{{}}},
		LayerShas: []string{"layer"},
	}

	testutils.MustUpdateFeature(t, features.ScannerV4RedHatLayers, true)
	imageReport := newReport()
	imageScan(metadata, imageReport, scannerVersion)
	assert.Empty(t, imageReport.GetPackageVulnerabilities())

	sbomReport := newReport()
	imageScan(nil, sbomReport, scannerVersion)
	assert.Equal(t, []string{"osv"}, sbomReport.GetPackageVulnerabilities()["package"].GetValues())
}

func TestFilterNotAffectedVulnerabilities(t *testing.T) {
	// Layer SHAs for test scenarios:
	// layer0 (index 0) - base layer
	// layer1 (index 1) - middle layer where AncestryPackage's buildinfo lives
	// layer2 (index 2) - user-added layer
	layerSHAToIndex := map[string]int32{
		"sha256:layer0": 0,
		"sha256:layer1": 1,
		"sha256:layer2": 2,
	}

	testcases := []struct {
		name             string
		report           *v4.VulnerabilityReport
		expectedPkgVulns map[string][]string
	}{
		{
			name: "nil PackageNotVulnerable - no filtering",
			report: &v4.VulnerabilityReport{
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
				},
				PackageNotVulnerable: nil,
			},
			expectedPkgVulns: map[string][]string{
				"go-pkg-1": {"vuln-1"},
			},
		},
		{
			name: "empty PackageNotVulnerable - no filtering",
			report: &v4.VulnerabilityReport{
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{},
			},
			expectedPkgVulns: map[string][]string{
				"go-pkg-1": {"vuln-1"},
			},
		},
		{
			name: "no ancestry package in PackageNotVulnerable - no filtering",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"binary-pkg": {Id: "binary-pkg", Kind: "binary"},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vuln-1": {
						Id:   "vuln-1",
						Name: "CVE-2024-1234",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1234"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"binary-pkg": {Values: []string{"vuln-1"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"go-pkg-1": {"vuln-1"},
			},
		},
		{
			name: "ancestry package covers package in same layer - CVE suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"ancestry-pkg": {Id: "ancestry-pkg", Kind: "ancestry", Name: "ubi9:9.4"},
						"go-pkg-1":     {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Environments: map[string]*v4.Environment_List{
						"ancestry-pkg": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
						"go-pkg-1":     {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vuln-1": {
						Id:   "vuln-1",
						Name: "CVE-2024-24786",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"ancestry-pkg": {Values: []string{"vuln-1"}},
				},
			},
			expectedPkgVulns: map[string][]string{},
		},
		{
			name: "ancestry package covers package in lower layer - CVE suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"ancestry-pkg": {Id: "ancestry-pkg", Kind: "ancestry", Name: "ubi9:9.4"},
						"go-pkg-1":     {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Environments: map[string]*v4.Environment_List{
						"ancestry-pkg": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
						"go-pkg-1":     {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vuln-1": {
						Id:   "vuln-1",
						Name: "CVE-2024-24786",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"ancestry-pkg": {Values: []string{"vuln-1"}},
				},
			},
			expectedPkgVulns: map[string][]string{},
		},
		{
			name: "package in user layer above ancestry - CVE NOT suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"ancestry-pkg": {Id: "ancestry-pkg", Kind: "ancestry", Name: "ubi9:9.4"},
						"go-pkg-1":     {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Environments: map[string]*v4.Environment_List{
						"ancestry-pkg": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
						"go-pkg-1":     {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer2"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vuln-1": {
						Id:   "vuln-1",
						Name: "CVE-2024-24786",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"ancestry-pkg": {Values: []string{"vuln-1"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"go-pkg-1": {"vuln-1"},
			},
		},
		{
			name: "alias matching - GHSA in vuln, CVE in not-affected aliases",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"ancestry-pkg": {Id: "ancestry-pkg", Kind: "ancestry", Name: "ubi9:9.4"},
						"go-pkg-1":     {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Environments: map[string]*v4.Environment_List{
						"ancestry-pkg": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
						"go-pkg-1":     {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"ghsa-vuln": {
						Id:   "ghsa-vuln",
						Name: "GHSA-8r3f-844c-mc37",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "ghsa", Name: "GHSA-8r3f-844c-mc37"},
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"cve-vuln": {
						Id:   "cve-vuln",
						Name: "CVE-2024-24786",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"ghsa-vuln"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"ancestry-pkg": {Values: []string{"cve-vuln"}},
				},
			},
			expectedPkgVulns: map[string][]string{},
		},
		{
			name: "no matching aliases - CVE NOT suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"ancestry-pkg": {Id: "ancestry-pkg", Kind: "ancestry", Name: "ubi9:9.4"},
						"go-pkg-1":     {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Environments: map[string]*v4.Environment_List{
						"ancestry-pkg": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
						"go-pkg-1":     {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vuln-1": {
						Id:   "vuln-1",
						Name: "CVE-2024-1111",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"vuln-2": {
						Id:   "vuln-2",
						Name: "CVE-2024-2222",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"ancestry-pkg": {Values: []string{"vuln-2"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"go-pkg-1": {"vuln-1"},
			},
		},
		{
			name: "package with no environment - not filtered (safe default)",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"ancestry-pkg": {Id: "ancestry-pkg", Kind: "ancestry", Name: "ubi9:9.4"},
						"go-pkg-1":     {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Environments: map[string]*v4.Environment_List{
						"ancestry-pkg": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vuln-1": {
						Id:   "vuln-1",
						Name: "CVE-2024-24786",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"ancestry-pkg": {Values: []string{"vuln-1"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"go-pkg-1": {"vuln-1"},
			},
		},
		{
			name: "vulnerability with no aliases - not filtered",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"ancestry-pkg": {Id: "ancestry-pkg", Kind: "ancestry", Name: "ubi9:9.4"},
						"go-pkg-1":     {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Environments: map[string]*v4.Environment_List{
						"ancestry-pkg": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
						"go-pkg-1":     {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vuln-1": {
						Id:      "vuln-1",
						Name:    "CVE-2024-24786",
						Aliases: nil,
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"ancestry-pkg": {Values: []string{"vuln-1"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"go-pkg-1": {"vuln-1"},
			},
		},
		{
			name: "multiple boundaries - each checked independently",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"ancestry-pkg-1": {Id: "ancestry-pkg-1", Kind: "ancestry", Name: "ubi9:9.4"},
						"ancestry-pkg-2": {Id: "ancestry-pkg-2", Kind: "ancestry", Name: "rhel:8"},
						"go-pkg-1":       {Id: "go-pkg-1", Kind: "binary", Name: "pkg1"},
						"go-pkg-2":       {Id: "go-pkg-2", Kind: "binary", Name: "pkg2"},
					},
					Environments: map[string]*v4.Environment_List{
						"ancestry-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
						"ancestry-pkg-2": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
						"go-pkg-1":       {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
						"go-pkg-2":       {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vuln-1": {
						Id:   "vuln-1",
						Name: "CVE-2024-1111",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"vuln-2": {
						Id:   "vuln-2",
						Name: "CVE-2024-2222",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1"}},
					"go-pkg-2": {Values: []string{"vuln-2"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"ancestry-pkg-1": {Values: []string{"vuln-1"}},
					"ancestry-pkg-2": {Values: []string{"vuln-2"}},
				},
			},
			expectedPkgVulns: map[string][]string{},
		},
		{
			name: "partial suppression - only matching CVE removed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"ancestry-pkg": {Id: "ancestry-pkg", Kind: "ancestry", Name: "ubi9:9.4"},
						"go-pkg-1":     {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Environments: map[string]*v4.Environment_List{
						"ancestry-pkg": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
						"go-pkg-1":     {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vuln-1": {
						Id:   "vuln-1",
						Name: "CVE-2024-1111",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"vuln-2": {
						Id:   "vuln-2",
						Name: "CVE-2024-2222",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"vuln-1", "vuln-2"}},
				},
				PackageNotVulnerable: map[string]*v4.StringList{
					"ancestry-pkg": {Values: []string{"vuln-1"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"go-pkg-1": {"vuln-2"},
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			filterNotAffectedVulnerabilities(tc.report, layerSHAToIndex)

			got := make(map[string][]string)
			for pkgID, vulns := range tc.report.GetPackageVulnerabilities() {
				got[pkgID] = vulns.GetValues()
			}
			assert.Equal(t, tc.expectedPkgVulns, got)
		})
	}
}

func TestFilterOSVSupersededByRedHatVEX(t *testing.T) {
	layerSHAToIndex := map[string]int32{
		"sha256:layer0": 0,
		"sha256:layer1": 1,
		"sha256:layer2": 2,
	}

	testcases := []struct {
		name             string
		report           *v4.VulnerabilityReport
		expectedPkgVulns map[string][]string
	}{
		{
			name: "nil/empty PackageVulnerabilities - no-op",
			report: &v4.VulnerabilityReport{
				PackageVulnerabilities: nil,
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-1111",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
				},
			},
			expectedPkgVulns: map[string][]string{},
		},
		{
			name: "no rhel-vex vuln in the report - not suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Environments: map[string]*v4.Environment_List{
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"osv-vuln": {
						Id:      "osv-vuln",
						Name:    "CVE-2024-24786",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"go-pkg-1": {Values: []string{"osv-vuln"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"go-pkg-1": {"osv-vuln"},
			},
		},
		{
			name: "two packages, same layer, share a CVE alias - OSV suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-24786",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"osv-vuln": {
						Id:      "osv-vuln",
						Name:    "CVE-2024-24786",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln"}},
					"go-pkg-1": {Values: []string{"osv-vuln"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1": {"vex-vuln"},
			},
		},
		{
			name: "two packages share a CVE alias, OSV package on a later layer - not suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer2"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-24786",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"osv-vuln": {
						Id:      "osv-vuln",
						Name:    "CVE-2024-24786",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln"}},
					"go-pkg-1": {Values: []string{"osv-vuln"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1":    {"vex-vuln"},
				"go-pkg-1": {"osv-vuln"},
			},
		},
		{
			name: "two packages, same layer, different vuln names, share a CVE alias - OSV suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-24786",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"osv-vuln": {
						Id:      "osv-vuln",
						Name:    "GHSA-8r3f-844c-mc37",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "ghsa", Name: "GHSA-8r3f-844c-mc37"},
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln"}},
					"go-pkg-1": {Values: []string{"osv-vuln"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1": {"vex-vuln"},
			},
		},
		{
			name: "no shared alias between an OSV vuln and a rhel-vex vuln - not suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-2222",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
					"osv-vuln": {
						Id:      "osv-vuln",
						Name:    "CVE-2024-1111",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln"}},
					"go-pkg-1": {Values: []string{"osv-vuln"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1":    {"vex-vuln"},
				"go-pkg-1": {"osv-vuln"},
			},
		},
		{
			name: "non-osv vuln sharing an alias with a rhel-vex vuln, same layer - not suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-24786",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"nvd-vuln": {
						Id:      "nvd-vuln",
						Name:    "CVE-2024-24786",
						Updater: "nvd",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln"}},
					"go-pkg-1": {Values: []string{"nvd-vuln"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1":    {"vex-vuln"},
				"go-pkg-1": {"nvd-vuln"},
			},
		},
		{
			name: "two pairs of packages, each pair sharing its own CVE alias - both OSV vulns suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"bin-2":    {Id: "bin-2", Kind: "binary", Name: "rhel8-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "pkg1"},
						"go-pkg-2": {Id: "go-pkg-2", Kind: "binary", Name: "pkg2"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"bin-2":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
						"go-pkg-2": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer1"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln-1": {
						Id:      "vex-vuln-1",
						Name:    "CVE-2024-1111",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"vex-vuln-2": {
						Id:      "vex-vuln-2",
						Name:    "CVE-2024-2222",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
					"osv-vuln-1": {
						Id:      "osv-vuln-1",
						Name:    "CVE-2024-1111",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"osv-vuln-2": {
						Id:      "osv-vuln-2",
						Name:    "CVE-2024-2222",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln-1"}},
					"bin-2":    {Values: []string{"vex-vuln-2"}},
					"go-pkg-1": {Values: []string{"osv-vuln-1"}},
					"go-pkg-2": {Values: []string{"osv-vuln-2"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1": {"vex-vuln-1"},
				"bin-2": {"vex-vuln-2"},
			},
		},
		{
			name: "partial suppression - only the matching OSV id is removed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-24786",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"osv-match": {
						Id:      "osv-match",
						Name:    "CVE-2024-24786",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"osv-other": {
						Id:      "osv-other",
						Name:    "CVE-2024-3333",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-3333"},
						},
					},
					"nvd-other": {
						Id:      "nvd-other",
						Name:    "CVE-2024-24786",
						Updater: "nvd",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln"}},
					"go-pkg-1": {Values: []string{"osv-match", "osv-other", "nvd-other"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1":    {"vex-vuln"},
				"go-pkg-1": {"osv-other", "nvd-other"},
			},
		},
		{
			name: "OSV package has no resolvable layer - not suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"bin-2":    {Id: "bin-2", Kind: "binary", Name: "rhel8-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
						"go-pkg-2": {Id: "go-pkg-2", Kind: "binary", Name: "pkg2"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"bin-2": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						// go-pkg-1 intentionally has no Environments entry.
						"go-pkg-2": {Environments: []*v4.Environment{{IntroducedIn: "sha256:unknown-layer"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln-1": {
						Id:      "vex-vuln-1",
						Name:    "CVE-2024-1111",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"vex-vuln-2": {
						Id:      "vex-vuln-2",
						Name:    "CVE-2024-2222",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
					"osv-vuln-1": {
						Id:      "osv-vuln-1",
						Name:    "CVE-2024-1111",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"osv-vuln-2": {
						Id:      "osv-vuln-2",
						Name:    "CVE-2024-2222",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln-1"}},
					"bin-2":    {Values: []string{"vex-vuln-2"}},
					"go-pkg-1": {Values: []string{"osv-vuln-1"}},
					"go-pkg-2": {Values: []string{"osv-vuln-2"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1":    {"vex-vuln-1"},
				"bin-2":    {"vex-vuln-2"},
				"go-pkg-1": {"osv-vuln-1"},
				"go-pkg-2": {"osv-vuln-2"},
			},
		},
		{
			name: "vuln ID missing from report.Vulnerabilities - kept, no panic",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"bin-2":    {Id: "bin-2", Kind: "binary", Name: "rhel8-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
						"go-pkg-2": {Id: "go-pkg-2", Kind: "binary", Name: "pkg2"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"bin-2":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
						"go-pkg-2": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln-1": {
						Id:      "vex-vuln-1",
						Name:    "CVE-2024-1111",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"vex-vuln-2": {
						Id:      "vex-vuln-2",
						Name:    "CVE-2024-2222",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
					"osv-vuln-2": {
						Id:      "osv-vuln-2",
						Name:    "CVE-2024-2222",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln-1"}},
					"bin-2":    {Values: []string{"vex-vuln-2"}},
					"go-pkg-1": {Values: []string{"missing-vuln-id"}},
					"go-pkg-2": {Values: []string{"osv-vuln-2"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1":    {"vex-vuln-1"},
				"bin-2":    {"vex-vuln-2"},
				"go-pkg-1": {"missing-vuln-id"},
			},
		},
		{
			name: "rhel-vex package has no resolvable layer - not suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"bin-2":    {Id: "bin-2", Kind: "binary", Name: "rhel8-container"},
						"bin-3":    {Id: "bin-3", Kind: "binary", Name: "other-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "pkg1"},
						"go-pkg-2": {Id: "go-pkg-2", Kind: "binary", Name: "pkg2"},
						"go-pkg-3": {Id: "go-pkg-3", Kind: "binary", Name: "pkg3"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						// bin-1 intentionally has no Environments entry.
						"bin-2":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:unknown-layer", RepositoryIds: []string{"rhcc-repo"}}}},
						"bin-3":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
						"go-pkg-2": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
						"go-pkg-3": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln-1": {
						Id:      "vex-vuln-1",
						Name:    "CVE-2024-1111",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"vex-vuln-2": {
						Id:      "vex-vuln-2",
						Name:    "CVE-2024-2222",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
					"vex-vuln-3": {
						Id:      "vex-vuln-3",
						Name:    "CVE-2024-3333",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-3333"},
						},
					},
					"osv-vuln-1": {
						Id:      "osv-vuln-1",
						Name:    "CVE-2024-1111",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-1111"},
						},
					},
					"osv-vuln-2": {
						Id:      "osv-vuln-2",
						Name:    "CVE-2024-2222",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-2222"},
						},
					},
					"osv-vuln-3": {
						Id:      "osv-vuln-3",
						Name:    "CVE-2024-3333",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-3333"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln-1"}},
					"bin-2":    {Values: []string{"vex-vuln-2"}},
					"bin-3":    {Values: []string{"vex-vuln-3"}},
					"go-pkg-1": {Values: []string{"osv-vuln-1"}},
					"go-pkg-2": {Values: []string{"osv-vuln-2"}},
					"go-pkg-3": {Values: []string{"osv-vuln-3"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1":    {"vex-vuln-1"},
				"bin-2":    {"vex-vuln-2"},
				"bin-3":    {"vex-vuln-3"},
				"go-pkg-1": {"osv-vuln-1"},
				"go-pkg-2": {"osv-vuln-2"},
			},
		},
		{
			name: "one rhel-vex vuln suppresses OSV vulns on two different packages",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
						"go-pkg-2": {Id: "go-pkg-2", Kind: "binary", Name: "github.com/other/vendored-copy"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
						"go-pkg-2": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-24786",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"osv-vuln-1": {
						Id:      "osv-vuln-1",
						Name:    "CVE-2024-24786",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"osv-vuln-2": {
						Id:      "osv-vuln-2",
						Name:    "CVE-2024-24786",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln"}},
					"go-pkg-1": {Values: []string{"osv-vuln-1"}},
					"go-pkg-2": {Values: []string{"osv-vuln-2"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1": {"vex-vuln"},
			},
		},
		{
			name: "rhel-vex package also has a different-updater vuln alongside it",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-24786",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
					"other-vuln": {
						Id:      "other-vuln",
						Name:    "CVE-2024-9999",
						Updater: "nvd",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-9999"},
						},
					},
					"osv-vuln": {
						Id:      "osv-vuln",
						Name:    "CVE-2024-24786",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln", "other-vuln"}},
					"go-pkg-1": {Values: []string{"osv-vuln"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1": {"vex-vuln", "other-vuln"},
			},
		},
		{
			name: "rhel-vex vuln with an empty alias list - not suppressed",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
						"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"vex-vuln": {
						Id:      "vex-vuln",
						Name:    "CVE-2024-24786",
						Updater: "rhel-vex",
						// Intentionally no aliases.
					},
					"osv-vuln": {
						Id:      "osv-vuln",
						Name:    "CVE-2024-24786",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-24786"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"bin-1":    {Values: []string{"vex-vuln"}},
					"go-pkg-1": {Values: []string{"osv-vuln"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"bin-1":    {"vex-vuln"},
				"go-pkg-1": {"osv-vuln"},
			},
		},
		{
			name: "Mixed RHCC (OCI) and RPM packages: only RHCC suppresses OSV",
			report: &v4.VulnerabilityReport{
				Contents: &v4.Contents{
					Packages: map[string]*v4.Package{
						"rhcc-pkg": {Id: "rhcc-pkg", Kind: "binary", Name: "ubi9-container"},
						"rpm-pkg":  {Id: "rpm-pkg", Kind: "binary", Name: "some-rpm-package"},
						"go-pkg":   {Id: "go-pkg", Kind: "binary", Name: "google.golang.org/protobuf"},
					},
					Repositories: map[string]*v4.Repository{
						"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
						"rhel-repo": {Id: "rhel-repo", Key: "rhel-cpe-repository"},
					},
					Environments: map[string]*v4.Environment_List{
						"rhcc-pkg": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
						"rpm-pkg":  {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhel-repo"}}}},
						"go-pkg":   {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
					},
				},
				Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
					"rhcc-vex-vuln": {
						Id:      "rhcc-vex-vuln",
						Name:    "CVE-2024-11111",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-11111"},
						},
					},
					"rpm-vex-vuln": {
						Id:      "rpm-vex-vuln",
						Name:    "CVE-2024-22222",
						Updater: "rhel-vex",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-22222"},
						},
					},
					"osv-vuln-1": {
						Id:      "osv-vuln-1",
						Name:    "CVE-2024-11111",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-11111"},
						},
					},
					"osv-vuln-2": {
						Id:      "osv-vuln-2",
						Name:    "CVE-2024-22222",
						Updater: "osv/go",
						Aliases: []*v4.VulnerabilityReport_Alias{
							{Space: "cve", Name: "CVE-2024-22222"},
						},
					},
				},
				PackageVulnerabilities: map[string]*v4.StringList{
					"rhcc-pkg": {Values: []string{"rhcc-vex-vuln"}},
					"rpm-pkg":  {Values: []string{"rpm-vex-vuln"}},
					"go-pkg":   {Values: []string{"osv-vuln-1", "osv-vuln-2"}},
				},
			},
			expectedPkgVulns: map[string][]string{
				"rhcc-pkg": {"rhcc-vex-vuln"},
				"rpm-pkg":  {"rpm-vex-vuln"},
				"go-pkg":   {"osv-vuln-2"},
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			filterOSVSupersededByRedHatVEX(tc.report, layerSHAToIndex)

			got := make(map[string][]string)
			for pkgID, vulns := range tc.report.GetPackageVulnerabilities() {
				got[pkgID] = vulns.GetValues()
			}
			assert.Equal(t, tc.expectedPkgVulns, got)
		})
	}
}

func TestFilterOSVSupersededByRedHatVEX_FeatureFlag(t *testing.T) {
	newReport := func() *v4.VulnerabilityReport {
		return &v4.VulnerabilityReport{
			Contents: &v4.Contents{
				Packages: map[string]*v4.Package{
					"bin-1":    {Id: "bin-1", Kind: "binary", Name: "ubi9-container"},
					"go-pkg-1": {Id: "go-pkg-1", Kind: "binary", Name: "google.golang.org/protobuf"},
				},
				Repositories: map[string]*v4.Repository{
					"rhcc-repo": {Id: "rhcc-repo", Key: "rhcc-container-repository"},
				},
				Environments: map[string]*v4.Environment_List{
					"bin-1":    {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0", RepositoryIds: []string{"rhcc-repo"}}}},
					"go-pkg-1": {Environments: []*v4.Environment{{IntroducedIn: "sha256:layer0"}}},
				},
			},
			Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
				"vex-vuln": {
					Id:      "vex-vuln",
					Name:    "CVE-2024-24786",
					Updater: "rhel-vex",
					Aliases: []*v4.VulnerabilityReport_Alias{
						{Space: "cve", Name: "CVE-2024-24786"},
					},
				},
				"osv-vuln": {
					Id:      "osv-vuln",
					Name:    "GHSA-osv-flag-test",
					Updater: "osv/go",
					Aliases: []*v4.VulnerabilityReport_Alias{
						{Space: "ghsa", Name: "GHSA-osv-flag-test"},
						{Space: "cve", Name: "CVE-2024-24786"},
					},
				},
			},
			PackageVulnerabilities: map[string]*v4.StringList{
				"bin-1":    {Values: []string{"vex-vuln"}},
				"go-pkg-1": {Values: []string{"osv-vuln"}},
			},
		}
	}
	metadata := &storage.ImageMetadata{
		V2:        &storage.V2Metadata{},
		V1:        &storage.V1Metadata{Layers: []*storage.ImageLayer{{Empty: false}}},
		LayerShas: []string{"sha256:layer0"},
	}
	const osvCVE = "GHSA-osv-flag-test"

	t.Run("flag off - OSV vuln survives", func(t *testing.T) {
		t.Setenv(features.ScannerV4SuppressOSVWithRedHatVEX.EnvVar(), "false")
		scan := imageScan(metadata, newReport(), scannerVersion)
		assert.True(t, hasCVE(scan, osvCVE), "expected %s to survive with the flag disabled", osvCVE)
	})

	t.Run("flag on - OSV vuln suppressed", func(t *testing.T) {
		t.Setenv(features.ScannerV4SuppressOSVWithRedHatVEX.EnvVar(), "true")
		scan := imageScan(metadata, newReport(), scannerVersion)
		assert.False(t, hasCVE(scan, osvCVE), "expected %s to be suppressed with the flag enabled", osvCVE)
	})
}

// hasCVE reports whether any component in scan carries a vulnerability whose
// Cve field matches cve.
func hasCVE(scan *storage.ImageScan, cve string) bool {
	for _, c := range scan.GetComponents() {
		for _, v := range c.GetVulns() {
			if v.GetCve() == cve {
				return true
			}
		}
	}
	return false
}

// TestVulnDataSource
//
// If this test fails due to a datasource format change
// a Central DB migration may be needed convert stored values to the
// new format.
func TestVulnDataSource(t *testing.T) {
	testcases := []struct {
		expected string
		os       string
		ccVuln   *v4.VulnerabilityReport_Vulnerability
	}{
		{
			expected: "",
			os:       "",
			ccVuln:   nil,
		},
		{
			expected: "",
			os:       "os",
			ccVuln:   nil,
		},
		{
			expected: "",
			os:       "os",
			ccVuln:   &v4.VulnerabilityReport_Vulnerability{},
		},
		{
			expected: "updater",
			os:       "",
			ccVuln: &v4.VulnerabilityReport_Vulnerability{
				Updater: "updater",
			},
		},
		{
			expected: "updater::os",
			os:       "os",
			ccVuln: &v4.VulnerabilityReport_Vulnerability{
				Updater: "updater",
			},
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.expected, func(t *testing.T) {
			name := vulnDataSource(testcase.ccVuln, testcase.os)
			assert.Equal(t, testcase.expected, name)
		})
	}
}

func TestVulnerabilities_DedupByCVEName(t *testing.T) {
	testutils.MustUpdateFeature(t, features.ScannerV4Dedupe, true)

	t.Run("duplicate CVEs are merged with highest severity", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2024-1", Description: "short",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_LOW,
				FixedInVersion:     "1.0.0",
			},
			"b": {
				Id: "b", Name: "CVE-2024-1", Description: "a much longer description",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_CRITICAL,
				FixedInVersion:     "2.0.0",
			},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		require.Len(t, got, 1)
		assert.Equal(t, "CVE-2024-1", got[0].GetCve())
		// Fix primary is "b" (higher fix version by best-effort comparison): fix fields from "b".
		assert.Equal(t, "2.0.0", got[0].GetFixedBy())
		// Advisories are the same (both nil), so summary comes from scoring
		// primary ("b" — higher severity).
		assert.Equal(t, "a much longer description", got[0].GetSummary())
		assert.Equal(t, storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY, got[0].GetSeverity())
	})

	t.Run("RHSA merge: newer advisory wins fix fields, same scoring", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2024-8176", Description: "stack overflow in libexpat",
				Advisory:           &v4.VulnerabilityReport_Advisory{Name: "RHSA-2025:3531", Link: "https://access.redhat.com/errata/RHSA-2025:3531"},
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_MODERATE,
				FixedInVersion:     "0:2.5.0-3.el9_5.3",
				Link:               "https://access.redhat.com/security/cve/CVE-2024-8176",
				CvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_RED_HAT,
						Url:    "https://access.redhat.com/security/cve/CVE-2024-8176",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 7.5, Vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:H"},
					},
				},
			},
			"b": {
				Id: "b", Name: "CVE-2024-8176", Description: "stack overflow in libexpat",
				Advisory:           &v4.VulnerabilityReport_Advisory{Name: "RHSA-2025:7444", Link: "https://access.redhat.com/errata/RHSA-2025:7444"},
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_MODERATE,
				FixedInVersion:     "0:2.5.0-5.el9_6",
				Link:               "https://access.redhat.com/security/cve/CVE-2024-8176",
				CvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_RED_HAT,
						Url:    "https://access.redhat.com/security/cve/CVE-2024-8176",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 7.5, Vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:H"},
					},
				},
			},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		require.Len(t, got, 1)
		assert.Equal(t, "CVE-2024-8176", got[0].GetCve())
		assert.Equal(t, "RHSA-2025:7444", got[0].GetAdvisory().GetName())
		assert.Equal(t, "0:2.5.0-5.el9_6", got[0].GetFixedBy())
	})

	t.Run("no advisory: more CVSS metrics wins scoring", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2026-33997", Description: "Off-by-one error",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_MODERATE,
				Link:               "https://osv.dev/vulnerability/GHSA-pxq6-2prw-chj9",
				CvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_OSV,
						Url:    "https://osv.dev/vulnerability/GHSA-pxq6-2prw-chj9",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 6.8, Vector: "CVSS:3.1/AV:N/AC:H/PR:N/UI:R/S:U/C:H/I:H/A:N"},
					},
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-2026-33997",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 8.1, Vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:R/S:U/C:H/I:H/A:N"},
					},
				},
			},
			"b": {
				Id: "b", Name: "CVE-2026-33997", Description: "Off-by-one error in github.com/docker/docker",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT,
				Link:               "https://nvd.nist.gov/vuln/detail/CVE-2026-33997",
				CvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-2026-33997",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 8.1, Vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:R/S:U/C:H/I:H/A:N"},
					},
				},
			},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		require.Len(t, got, 1)
		assert.Equal(t, "CVE-2026-33997", got[0].GetCve())
		// A wins scoring (2 metrics > 1): summary, severity from A.
		assert.Equal(t, "Off-by-one error", got[0].GetSummary())
		assert.Len(t, got[0].GetCvssMetrics(), 2)
	})

	t.Run("no advisory: entry with fix wins over entry without", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2026-34040", Description: "AuthZ plugin bypass",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT,
				FixedInVersion:     "29.3.1",
				Link:               "https://osv.dev/vulnerability/GHSA-x744-4wpc-v9h2",
				CvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_OSV,
						Url:    "https://osv.dev/vulnerability/GHSA-x744-4wpc-v9h2",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 8.8, Vector: "CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:C/C:H/I:H/A:H"},
					},
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-2026-34040",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 7.8, Vector: "CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H"},
					},
				},
			},
			"b": {
				Id: "b", Name: "CVE-2026-34040", Description: "AuthZ plugin bypass in github.com/docker/docker",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT,
				Link:               "https://nvd.nist.gov/vuln/detail/CVE-2026-34040",
				CvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-2026-34040",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 7.8, Vector: "CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H"},
					},
				},
			},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		require.Len(t, got, 1)
		assert.Equal(t, "CVE-2026-34040", got[0].GetCve())
		assert.Equal(t, "29.3.1", got[0].GetFixedBy())
		// A wins scoring (2 metrics > 1).
		assert.Equal(t, "AuthZ plugin bypass", got[0].GetSummary())
		assert.Len(t, got[0].GetCvssMetrics(), 2)
	})

	t.Run("no advisory: same metric count and severity, higher CVSS base score wins", func(t *testing.T) {
		// Same number of CVSS metrics, same severity — the higher base
		// score breaks the tie and its scoring fields are selected.
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2024-9999", Description: "lower score entry",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT,
				FixedInVersion:     "1.0.0",
				Link:               "https://example.com/low",
				CvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-2024-9999",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 5.9, Vector: "CVSS:3.1/AV:N/AC:H/PR:N/UI:N/S:U/C:N/I:N/A:H"},
					},
				},
			},
			"b": {
				Id: "b", Name: "CVE-2024-9999", Description: "higher score entry",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT,
				FixedInVersion:     "1.0.0",
				Link:               "https://example.com/high",
				CvssMetrics: []*v4.VulnerabilityReport_Vulnerability_CVSS{
					{
						Source: v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD,
						Url:    "https://nvd.nist.gov/vuln/detail/CVE-2024-9999",
						V3:     &v4.VulnerabilityReport_Vulnerability_CVSS_V3{BaseScore: 7.5, Vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:H"},
					},
				},
			},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		require.Len(t, got, 1)
		assert.Equal(t, "CVE-2024-9999", got[0].GetCve())
		// B wins scoring (higher base score: 7.5 > 5.9).
		assert.Equal(t, "higher score entry", got[0].GetSummary())
		assert.InDelta(t, 7.5, got[0].GetCvss(), 0.01)
	})

	t.Run("duplicate RHSA names are deduped", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {Id: "a", Name: "RHSA-2024:100"},
			"b": {Id: "b", Name: "RHSA-2024:100"},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		assert.Len(t, got, 1)
	})

	t.Run("no duplicates passes through", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {Id: "a", Name: "CVE-2024-1"},
			"b": {Id: "b", Name: "CVE-2024-2"},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		assert.Len(t, got, 2)
	})

	t.Run("feature flag off disables dedupe", func(t *testing.T) {
		testutils.MustUpdateFeature(t, features.ScannerV4Dedupe, false)
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {Id: "a", Name: "CVE-2024-1"},
			"b": {Id: "b", Name: "CVE-2024-1"},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		assert.Len(t, got, 2)
	})

	t.Run("higher fix version wins when all else equal", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2024-1",
				FixedInVersion: "1.2.3",
			},
			"b": {
				Id: "b", Name: "CVE-2024-1",
				FixedInVersion: "1.2.5",
			},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		require.Len(t, got, 1)
		assert.Equal(t, "1.2.5", got[0].GetFixedBy())
	})

	t.Run("three duplicates merge rolling", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2024-1",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_LOW,
				FixedInVersion:     "1.0.0",
			},
			"b": {
				Id: "b", Name: "CVE-2024-1",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_CRITICAL,
				FixedInVersion:     "2.0.0",
			},
			"c": {
				Id: "c", Name: "CVE-2024-1",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_MODERATE,
				FixedInVersion:     "3.0.0",
			},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b", "c"}, "", "")
		require.Len(t, got, 1)
		// Scoring: "b" wins (CRITICAL > MODERATE > LOW).
		assert.Equal(t, storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY, got[0].GetSeverity())
		// Fix: "c" wins (3.0.0 > 2.0.0 > 1.0.0 by best-effort compare).
		assert.Equal(t, "3.0.0", got[0].GetFixedBy())
	})

	t.Run("equal scoring keeps first-seen", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2024-1", Description: "first",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_LOW,
			},
			"b": {
				Id: "b", Name: "CVE-2024-1", Description: "second",
				NormalizedSeverity: v4.VulnerabilityReport_Vulnerability_SEVERITY_LOW,
			},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		require.Len(t, got, 1)
		// Equal scoring — first-seen ("a") keeps its summary.
		assert.Equal(t, "first", got[0].GetSummary())
	})

	t.Run("dst fix matches pkgFixedBy, src fix does not", func(t *testing.T) {
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2024-1",
				FixedInVersion: "2.0.0",
			},
			"b": {
				Id: "b", Name: "CVE-2024-1",
				FixedInVersion: "1.5.0",
			},
		}
		// "a" matches pkgFixedBy, "b" does not — "a" keeps its fix.
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "2.0.0")
		require.Len(t, got, 1)
		assert.Equal(t, "2.0.0", got[0].GetFixedBy())
	})

	t.Run("later fix date wins with no fix version", func(t *testing.T) {
		earlier := protocompat.GetProtoTimestampFromSeconds(1700000000)
		later := protocompat.GetProtoTimestampFromSeconds(1710000000)
		vulnMap := map[string]*v4.VulnerabilityReport_Vulnerability{
			"a": {
				Id: "a", Name: "CVE-2024-1",
				Advisory:       &v4.VulnerabilityReport_Advisory{Name: "RHSA-2024:100"},
				FixedInVersion: "1.0.0",
				FixedDate:      earlier,
			},
			"b": {
				Id: "b", Name: "CVE-2024-1",
				Advisory:  &v4.VulnerabilityReport_Advisory{Name: "RHSA-2024:200"},
				FixedDate: later,
			},
		}
		got := vulnerabilities(vulnMap, []string{"a", "b"}, "", "")
		require.Len(t, got, 1)
		// "b" wins on fix date — fix version is empty from "b".
		assert.Equal(t, "RHSA-2024:200", got[0].GetAdvisory().GetName())
		assert.Equal(t, "", got[0].GetFixedBy())
	})
}

func TestCompareNumericSegments(t *testing.T) {
	testcases := map[string]struct {
		a, b     string
		expected int
	}{
		"equal":                            {"1.2.3", "1.2.3", 0},
		"semver less":                      {"1.2.3", "1.2.5", -1},
		"semver greater":                   {"2.0.0", "1.9.9", 1},
		"major differs":                    {"1.0.0", "2.0.0", -1},
		"rpm style":                        {"0:1.2.3-4.el8", "0:1.2.3-5.el8", -1},
		"rpm epoch differs":                {"0:1.2.3-4.el8", "1:1.2.3-4.el8", -1},
		"longer version wins":              {"1.2.3", "1.2.3.1", -1},
		"shorter version loses":            {"1.2.3.1", "1.2.3", 1},
		"debian style":                     {"1.2.3-4ubuntu5", "1.2.3-4ubuntu6", -1},
		"same numeric diff suffix":         {"1.2.3-alpha", "1.2.3-beta", -1},
		"more segments but smaller values": {"0.0.0.0.1", "1.0.0", -1},
		"fewer segments but larger values": {"2.0", "1.9.9.9.9", 1},
		"empty equal":                      {"", "", 0},
	}
	for name, tt := range testcases {
		t.Run(name, func(t *testing.T) {
			got := compareNumericSegments(tt.a, tt.b)
			assert.Equal(t, tt.expected, got)
			if tt.expected != 0 {
				reverse := compareNumericSegments(tt.b, tt.a)
				assert.Equal(t, -tt.expected, reverse)
			}
		})
	}
}

func TestVulnOrigin(t *testing.T) {
	testcases := map[string]struct {
		updater  string
		expected storage.VulnOrigin
	}{
		"empty":                     {"", storage.VulnOrigin_VULN_ORIGIN_OTHER},
		"unknown updater":           {"something-else", storage.VulnOrigin_VULN_ORIGIN_OTHER},
		"alpine main":               {"alpine-main-v3.18-updater", storage.VulnOrigin_VULN_ORIGIN_ALPINE},
		"alpine community":          {"alpine-community-v3.21-updater", storage.VulnOrigin_VULN_ORIGIN_ALPINE},
		"alpine edge":               {"alpine-main-edge-updater", storage.VulnOrigin_VULN_ORIGIN_ALPINE},
		"aws AL2":                   {"aws-AL2-updater", storage.VulnOrigin_VULN_ORIGIN_AMAZON},
		"aws AL2023":                {"aws-AL2023-updater", storage.VulnOrigin_VULN_ORIGIN_AMAZON},
		"debian":                    {"debian/updater", storage.VulnOrigin_VULN_ORIGIN_DEBIAN},
		"oracle":                    {"oracle-2024-updater", storage.VulnOrigin_VULN_ORIGIN_ORACLE},
		"osv go":                    {"osv/go", storage.VulnOrigin_VULN_ORIGIN_OSV},
		"osv maven":                 {"osv/maven", storage.VulnOrigin_VULN_ORIGIN_OSV},
		"osv npm":                   {"osv/npm", storage.VulnOrigin_VULN_ORIGIN_OSV},
		"photon":                    {"photon-updater-photon3", storage.VulnOrigin_VULN_ORIGIN_PHOTON},
		"rhel vex":                  {"rhel-vex", storage.VulnOrigin_VULN_ORIGIN_RED_HAT},
		"suse leap":                 {"suse-updater-opensuse.leap.15.6", storage.VulnOrigin_VULN_ORIGIN_SUSE},
		"suse enterprise":           {"suse-updater-suse.linux.enterprise.server.15", storage.VulnOrigin_VULN_ORIGIN_SUSE},
		"ubuntu focal":              {"ubuntu/updater/focal", storage.VulnOrigin_VULN_ORIGIN_UBUNTU},
		"ubuntu noble":              {"ubuntu/updater/noble", storage.VulnOrigin_VULN_ORIGIN_UBUNTU},
		"prefix only alpine":        {"alpine-", storage.VulnOrigin_VULN_ORIGIN_ALPINE},
		"near miss alpine no dash":  {"alpine", storage.VulnOrigin_VULN_ORIGIN_OTHER},
		"near miss debian no slash": {"debian-updater", storage.VulnOrigin_VULN_ORIGIN_OTHER},
	}
	for name, tt := range testcases {
		t.Run(name, func(t *testing.T) {
			got := vulnOrigin(tt.updater)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestFilterRedHatLayerGoOSVVulnerabilities(t *testing.T) {
	newReport := func() *v4.VulnerabilityReport {
		packages := map[string]*v4.Package{}
		environments := map[string]*v4.Environment_List{}
		pkgVulns := map[string]*v4.StringList{}
		add := func(id, introducedIn, packageDB string, vulns []string) {
			packages[id] = &v4.Package{Id: id, Kind: "binary"}
			environments[id] = &v4.Environment_List{Environments: []*v4.Environment{{IntroducedIn: introducedIn, PackageDb: packageDB}}}
			pkgVulns[id] = &v4.StringList{Values: vulns}
		}
		add("go-base", "base", "go:base", []string{"osv-go", "redhat"})
		add("go-rh", "rh", "go:rh", []string{"osv-go"})
		add("go-user", "user", "go:user", []string{"osv-go"})
		add("rpm-rh", "rh", "sqlite:var/lib/rpm", []string{"osv-go"})
		add("go-rh-other-osv", "rh", "go:rh2", []string{"osv-java"})

		packages["rh-ancestry"] = &v4.Package{Id: "rh-ancestry", Kind: "ancestry"}
		environments["rh-ancestry"] = &v4.Environment_List{Environments: []*v4.Environment{{IntroducedIn: "rh", RepositoryIds: []string{"rhcc"}}}}

		return &v4.VulnerabilityReport{
			Contents: &v4.Contents{
				Packages:     packages,
				Repositories: map[string]*v4.Repository{"rhcc": {Key: "rhcc-container-repository"}},
				Environments: environments,
			},
			Vulnerabilities: map[string]*v4.VulnerabilityReport_Vulnerability{
				"osv-go":   {Updater: "osv/go", Name: "GO-TEST-1"},
				"osv-java": {Updater: "osv/java", Name: "GHSA-TEST-1"},
				"redhat":   {Updater: "rhel-vex", Name: "CVE-TEST-1"},
			},
			PackageVulnerabilities: pkgVulns,
		}
	}

	tests := map[string]struct {
		prepare func(*v4.VulnerabilityReport)
		indices map[string]int32
		want    map[string][]string
	}{
		"osv/go at or below the Red Hat ancestry layer is suppressed": {
			indices: map[string]int32{"base": 0, "rh": 1, "user": 2},
			want: map[string][]string{
				"go-base":         {"redhat"},
				"go-user":         {"osv-go"},
				"rpm-rh":          {"osv-go"},
				"go-rh-other-osv": {"osv-java"},
			},
		},
		"no Red Hat ancestry leaves findings alone": {
			prepare: func(r *v4.VulnerabilityReport) {
				delete(r.GetContents().GetEnvironments(), "rh-ancestry")
			},
			indices: map[string]int32{"base": 0, "rh": 1, "user": 2},
			want: map[string][]string{
				"go-base":         {"osv-go", "redhat"},
				"go-rh":           {"osv-go"},
				"go-user":         {"osv-go"},
				"rpm-rh":          {"osv-go"},
				"go-rh-other-osv": {"osv-java"},
			},
		},
		"SBOM without layer order leaves findings alone": {
			want: map[string][]string{
				"go-base":         {"osv-go", "redhat"},
				"go-rh":           {"osv-go"},
				"go-user":         {"osv-go"},
				"rpm-rh":          {"osv-go"},
				"go-rh-other-osv": {"osv-java"},
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			report := newReport()
			if tc.prepare != nil {
				tc.prepare(report)
			}
			filterRedHatLayerGoOSVVulnerabilities(report, tc.indices)
			got := report.GetPackageVulnerabilities()
			assert.Len(t, got, len(tc.want))
			for pkgID, wantVulns := range tc.want {
				assert.Equal(t, wantVulns, got[pkgID].GetValues(), "package %s", pkgID)
			}
		})
	}
}

func TestImageScanGoOSVInRedHatLayersFlag(t *testing.T) {
	newReport := func() *v4.VulnerabilityReport {
		return &v4.VulnerabilityReport{
			Contents: &v4.Contents{
				Packages: map[string]*v4.Package{
					"marker":  {Kind: "ancestry"},
					"package": {Kind: "binary"},
				},
				Repositories: map[string]*v4.Repository{"rhcc": {Key: "rhcc-container-repository"}},
				Environments: map[string]*v4.Environment_List{
					"marker":  {Environments: []*v4.Environment{{IntroducedIn: "layer", RepositoryIds: []string{"rhcc"}}}},
					"package": {Environments: []*v4.Environment{{IntroducedIn: "layer", PackageDb: "go:catalogd"}}},
				},
			},
			Vulnerabilities:        map[string]*v4.VulnerabilityReport_Vulnerability{"osv": {Updater: "osv/go", Name: "CVE-TEST-GO-1"}},
			PackageVulnerabilities: map[string]*v4.StringList{"package": {Values: []string{"osv"}}},
		}
	}
	metadata := &storage.ImageMetadata{
		V1:        &storage.V1Metadata{Layers: []*storage.ImageLayer{{}}},
		LayerShas: []string{"layer"},
	}

	t.Run("flag off - OSV vuln survives", func(t *testing.T) {
		t.Setenv(features.ScannerV4SuppressGoOSVInRedHatLayers.EnvVar(), "false")
		scan := imageScan(metadata, newReport(), scannerVersion)
		assert.True(t, hasCVE(scan, "CVE-TEST-GO-1"), "expected the OSV vuln to survive with the flag disabled")
	})

	t.Run("flag on - OSV vuln suppressed", func(t *testing.T) {
		t.Setenv(features.ScannerV4SuppressGoOSVInRedHatLayers.EnvVar(), "true")
		scan := imageScan(metadata, newReport(), scannerVersion)
		assert.False(t, hasCVE(scan, "CVE-TEST-GO-1"), "expected the OSV vuln to be suppressed with the flag enabled")
	})
}
