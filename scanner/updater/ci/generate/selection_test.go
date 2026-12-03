package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unique"

	"github.com/quay/claircore"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/quay/claircore/libvuln/jsonblob"
	"github.com/quay/claircore/toolkit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBundleRetainsNVDDescriptionReferences(t *testing.T) {
	const selected = "CVE-2026-1000"
	const descriptionCVE = "CVE-2026-10001"
	const descriptionGHSA = "GHSA-aaaa-bbbb-cccc"
	const unselected = "CVE-2026-1002"
	const unselectedDescriptionCVE = "CVE-2026-1003"
	const nvd = "nvd.json.zst"
	const csaf = "stackrox-rhel-csaf.json.zst"
	ctx := t.Context()

	selectedRecord := &claircore.Vulnerability{
		Name:        selected,
		Package:     &claircore.Package{Name: "selected"},
		Description: "Related to " + descriptionCVE + " and " + descriptionGHSA,
	}
	advisories, err := jsonblob.New()
	require.NoError(t, err)
	_, err = advisories.UpdateVulnerabilities(ctx, "advisories", "source", []*claircore.Vulnerability{selectedRecord})
	require.NoError(t, err)
	var advisoryJSON bytes.Buffer
	require.NoError(t, advisories.Store(&advisoryJSON))
	selectedJSON := bytes.Clone(advisoryJSON.Bytes())
	_, err = advisories.UpdateVulnerabilities(ctx, "advisories", "unselected", []*claircore.Vulnerability{{
		Name: unselected, Package: &claircore.Package{Name: "unselected"}, Description: "Related to " + unselectedDescriptionCVE,
	}})
	require.NoError(t, err)
	require.NoError(t, advisories.Store(&advisoryJSON))

	enrichment, err := jsonblob.New()
	require.NoError(t, err)
	var records []driver.EnrichmentRecord
	for _, id := range []string{selected, descriptionCVE, descriptionGHSA, unselectedDescriptionCVE} {
		records = append(records, driver.EnrichmentRecord{Tags: []string{id}, Enrichment: json.RawMessage(`{}`)})
	}
	_, err = enrichment.UpdateEnrichments(ctx, "enrichment", "source", records)
	require.NoError(t, err)
	var enrichmentJSON bytes.Buffer
	require.NoError(t, enrichment.Store(&enrichmentJSON))

	var members []testArchiveMember
	for _, name := range requiredMemberNames() {
		records := advisoryJSON.Bytes()
		switch name {
		case "manual.json.zst":
			records = selectedJSON
		case csaf, nvd:
			records = enrichmentJSON.Bytes()
		}
		members = append(members, testArchiveMember{Name: name, Records: records})
	}
	input := buildSourceArchive(t, members)
	var output bytes.Buffer
	revision := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	require.NoError(t, buildBundle(ctx, input, &output, revision, selectionConfig{testIDs: newIDSet(selected)}))
	filtered, err := zip.NewReader(bytes.NewReader(output.Bytes()), int64(output.Len()))
	require.NoError(t, err)
	enrichmentMembers, err := readSourceMembers(filtered, []string{csaf, nvd})
	require.NoError(t, err)
	for member, want := range map[string][]string{
		csaf: {selected},
		nvd:  {selected, descriptionCVE},
	} {
		var tags []string
		err := readMember(ctx, enrichmentMembers[member], func(_ *driver.UpdateOperation, _ *claircore.Vulnerability, record *driver.EnrichmentRecord) error {
			tags = append(tags, record.Tags...)
			return nil
		})
		require.NoError(t, err)
		assert.ElementsMatch(t, want, tags, member)
	}
}

func TestSelectVulnerability(t *testing.T) {
	config := selectionConfig{
		testIDs: newIDSet("CVE-2025-15467", "RHSA-2022:7288", "ALAS2-2024-100"),
		packages: packageSelection{
			Distributions: map[string]idSet{"ubuntu/20.04": newIDSet("curl")},
			Repositories:  map[string]idSet{"maven": newIDSet("org.drools:drools-core")},
		},
	}
	for name, tc := range map[string]struct {
		vulnerability claircore.Vulnerability
		packageName   string
		mode          selectionMode
		keep          bool
	}{
		"decorated Ubuntu advisory": {
			vulnerability: claircore.Vulnerability{Name: "CVE-2025-15467 (openssl)"},
			packageName:   "openssl",
			keep:          true,
		},
		"OSV alias": {
			vulnerability: claircore.Vulnerability{
				Name:    "GHSA-aaaa-bbbb-cccc",
				Aliases: []claircore.Alias{{Space: unique.Make("CVE"), Name: "2025-15467"}},
			},
			packageName: "openssl",
			keep:        true,
		},
		"link advisory": {
			vulnerability: claircore.Vulnerability{Links: "https://example.invalid/ALAS2-2024-100.html"},
			packageName:   "curl",
			keep:          true,
		},
		"description does not select": {
			vulnerability: claircore.Vulnerability{Description: "See CVE-2025-15467"},
			packageName:   "openssl",
		},
		"package selected by distribution": {
			vulnerability: claircore.Vulnerability{Dist: &claircore.Distribution{DID: "ubuntu", VersionID: "20.04"}},
			packageName:   "curl",
			mode:          selectPackages,
			keep:          true,
		},
		"package in another distribution version": {
			vulnerability: claircore.Vulnerability{Dist: &claircore.Distribution{DID: "ubuntu", VersionID: "24.04"}},
			packageName:   "curl",
			mode:          selectPackages,
		},
		"package selected by repository": {
			vulnerability: claircore.Vulnerability{Repo: &claircore.Repository{Name: "maven"}},
			packageName:   "org.drools:drools-core",
			mode:          selectPackages,
			keep:          true,
		},
		"Alpine 3.9 baseline package": {
			vulnerability: claircore.Vulnerability{Dist: &claircore.Distribution{DID: "alpine", VersionID: "3.9"}},
			packageName:   "nginx",
			mode:          selectAlpinePackages,
			keep:          true,
		},
		"Alpine newer baseline package": {
			vulnerability: claircore.Vulnerability{Dist: &claircore.Distribution{DID: "alpine", VersionID: "3.15"}},
			packageName:   "nginx",
			mode:          selectAlpinePackages,
		},
		"all named manual records": {
			packageName: "fixture",
			mode:        selectAllVulnerabilities,
			keep:        true,
		},
		"nameless records are excluded": {
			mode: selectAllVulnerabilities,
		},
	} {
		t.Run(name, func(t *testing.T) {
			tc.vulnerability.Package = &claircore.Package{Name: tc.packageName}
			assert.Equal(t, tc.keep, config.keepVulnerability(&tc.vulnerability, tc.mode))
		})
	}
}

func TestVulnerabilityIDsAndScope(t *testing.T) {
	vuln := &claircore.Vulnerability{
		Name:    "CVE-2022-1111 (test)",
		Links:   "https://example.invalid/RHSA-2022:7288",
		Self:    claircore.Alias{Space: unique.Make("GO"), Name: "2024-100"},
		Aliases: []claircore.Alias{{Space: unique.Make("GHSA"), Name: "aaaa-bbbb-cccc"}},
		Repo:    &claircore.Repository{Name: "cpe:2.3:a:redhat:openshift:4.10:*:el8:*:*:*:*:*"},
	}
	var found []string
	vulnerabilityIDs(vuln, func(id string) { found = append(found, id) })
	assert.Equal(t, []string{"CVE-2022-1111", "RHSA-2022:7288", "GO-2024-100", "GHSA-aaaa-bbbb-cccc"}, found)
	assert.Equal(t, "rhel:8", vulnerabilityScope(vuln))
	vuln.Repo.Name = "cpe:2.3:o:redhat:enterprise_linux:9.4:*:baseos:*:*:*:*:*"
	assert.Equal(t, "rhel:9", vulnerabilityScope(vuln))
	vuln.Dist = &claircore.Distribution{DID: "alpine", VersionID: "3.16"}
	assert.Equal(t, "alpine:3.16", vulnerabilityScope(vuln))
}

func TestLoadFixtureFindings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scanner-cases.json")
	require.NoError(t, os.WriteFile(path, []byte(`[
	  {"namespace":"alpine:3.9","disabled_reason":"skip","expected_features":[{"Name":"skip","Vulnerabilities":[{"Name":"CVE-2026-1"}]}]},
	  {"namespace":"alpine:3.9","expected_features":[
	    {"Name":"org.example:test","Location":"jar:test.jar","Vulnerabilities":[{"Name":"GHSA-aaaa-bbbb-cccc"}]},
	    {"Name":"express","Location":"nodejs:package.json","Vulnerabilities":[{"Name":"CVE-2026-2"}]},
	    {"Name":"busybox","Vulnerabilities":[{"Name":"CVE-2026-3"}]}
	  ]}
	]`), 0o600))
	findings, err := loadFixtureFindings(path)
	require.NoError(t, err)
	assert.Equal(t, map[fixtureFinding]struct{}{
		{id: "GHSA-aaaa-bbbb-cccc", scope: "maven", pkg: "org.example:test"}: {},
		{id: "CVE-2026-2", scope: "npm", pkg: "express"}:                     {},
		{id: "CVE-2026-3", scope: "alpine:3.9", pkg: "busybox"}:              {},
	}, findings)
}

func TestFixtureMatcherVersions(t *testing.T) {
	for name, tc := range map[string]struct {
		scope, pkg, version, fixed string
		want                       bool
	}{
		"Spring vulnerable":    {"maven", "spring-webflux", "5.3.17", "introduced=5.3.0&fixed=5.3.18", true},
		"Spring already fixed": {"maven", "spring-webflux", "5.3.17", "introduced=5.3.0&fixed=5.3.17", false},
		"Spring later branch":  {"maven", "spring-webflux", "5.3.17", "introduced=6.0.0&fixed=6.0.5", false},
		"Ubuntu vulnerable":    {"ubuntu:22.04", "openssl", "3.0.2-0ubuntu1.6", "0:3.0.2-0ubuntu1.7", true},
		"Ubuntu already fixed": {"ubuntu:22.04", "openssl", "3.0.2-0ubuntu1.7", "0:3.0.2-0ubuntu1.7", false},
	} {
		t.Run(name, func(t *testing.T) {
			finding := fixtureFinding{scope: tc.scope, pkg: tc.pkg, version: tc.version}
			advisory := &claircore.Vulnerability{
				Package:        &claircore.Package{Name: tc.pkg},
				FixedInVersion: tc.fixed,
			}
			if tc.scope == "maven" {
				advisory.Repo = &claircore.Repository{Name: "maven"}
			} else {
				advisory.Dist = &claircore.Distribution{DID: "ubuntu", VersionID: "22.04"}
			}
			matched, err := finding.matchesVersion(t.Context(), advisory)
			require.NoError(t, err)
			assert.Equal(t, tc.want, matched)
		})
	}
}

func TestFixtureBinaryAdvisoryDoesNotMatchSourceAlias(t *testing.T) {
	finding := fixtureFinding{scope: "rhel:8", pkg: "nodejs-full-i18n", version: "1:10.21.0-3.el8", arch: "x86_64",
		repositoryCPE: "cpe:2.3:a:redhat:enterprise_linux:8:*:appstream:*:*:*:*:*"}
	advisory := &claircore.Vulnerability{
		Package:        &claircore.Package{Name: "nodejs", Kind: types.BinaryPackage},
		Repo:           &claircore.Repository{Name: "cpe:2.3:a:redhat:enterprise_linux:8:*:appstream:*:*:*:*:*", Key: "rhel-cpe-repository"},
		FixedInVersion: "1:10.23.1-1.el8",
	}
	matched, err := finding.matchesVersion(t.Context(), advisory)
	require.NoError(t, err)
	assert.False(t, matched)

	advisory.Package.Kind = types.SourcePackage
	matched, err = finding.matchesVersion(t.Context(), advisory)
	require.NoError(t, err)
	assert.True(t, matched)

	advisory.FixedInVersion = "0:10.23.1-1.el8"
	matched, err = finding.matchesVersion(t.Context(), advisory)
	require.NoError(t, err)
	assert.False(t, matched, "an installed epoch must be retained for source-package matches")
}
