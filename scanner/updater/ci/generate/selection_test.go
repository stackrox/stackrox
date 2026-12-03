package main

import (
	"os"
	"path/filepath"
	"testing"
	"unique"

	"github.com/quay/claircore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
		{"GHSA-aaaa-bbbb-cccc", "maven", "org.example:test"}: {},
		{"CVE-2026-2", "npm", "express"}:                     {},
		{"CVE-2026-3", "alpine:3.9", "busybox"}:              {},
	}, findings)
}
