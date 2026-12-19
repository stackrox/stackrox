package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/quay/claircore"
	"github.com/quay/claircore/rhel/rhcc"
	"github.com/quay/claircore/toolkit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRHELFixtureUsesDeclaredRepository(t *testing.T) {
	const (
		baseOS    = "cpe:2.3:o:redhat:enterprise_linux:8:*:baseos:*:*:*:*:*"
		openShift = "cpe:2.3:a:redhat:openshift:4.10:*:el8:*:*:*:*:*"
	)
	for name, test := range map[string]struct {
		fixtureCPE  string
		advisoryCPE string
		affected    bool
	}{
		"OpenShift only": {
			fixtureCPE:  baseOS,
			advisoryCPE: openShift,
		},
		"equivalent BaseOS": {
			fixtureCPE:  baseOS,
			advisoryCPE: "cpe:/o:redhat:enterprise_linux:8::baseos",
			affected:    true,
		},
		"product without an OS target": {
			fixtureCPE:  openShift,
			advisoryCPE: "cpe:2.3:a:redhat:openshift:4.10:*:*:*:*:*:*:*",
			affected:    true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			const advisoryID = "CVE-2026-1234"
			path := filepath.Join(t.TempDir(), "image-tests.json")
			fixture := fmt.Sprintf(`[{"namespace":"rhel:8","expected_features":[{"Name":"freetype","Version":"2.9.1-4.el8","Arch":"x86_64","RepositoryCPE":%q,"Vulnerabilities":[{"Name":%q}]}]}]`, test.fixtureCPE, advisoryID)
			require.NoError(t, os.WriteFile(path, []byte(fixture), 0o600))
			findings, err := loadFixtureFindings(path)
			require.NoError(t, err)
			require.Len(t, findings, 1)
			validator := newBundleValidation(findings, nil)
			require.NoError(t, validator.recordVulnerability(t.Context(), "rhel-vex.json.zst", &claircore.Vulnerability{
				Name:           advisoryID,
				Package:        &claircore.Package{Name: "freetype", Kind: types.BinaryPackage},
				FixedInVersion: "0:2.9.1-4.el8_3.1",
				Repo:           &claircore.Repository{Name: test.advisoryCPE, Key: rhelRepositoryKey},
			}))
			assert.Equal(t, test.affected, len(validator.unmatched) == 0)
		})
	}
}

func TestLegacyRHELContainerUsesContainerVersion(t *testing.T) {
	finding := fixtureFinding{scope: "rhel:8", pkg: "image", version: "4.4.0"}
	advisory := &claircore.Vulnerability{
		Package:        &claircore.Package{Name: finding.pkg, Kind: types.AncestryPackage},
		FixedInVersion: "4.5.0",
		Repo:           &claircore.Repository{Key: rhcc.RepositoryKey},
	}
	affected, err := finding.matchesVersion(t.Context(), advisory)
	require.NoError(t, err)
	assert.True(t, affected)

	finding.version = advisory.FixedInVersion
	affected, err = finding.matchesVersion(t.Context(), advisory)
	require.NoError(t, err)
	assert.False(t, affected)
}

func TestNginxCoverageRequiresRealFixedVersion(t *testing.T) {
	const advisoryID = "CVE-2019-20372"
	for name, fixture := range map[string]struct {
		fixedVersion string
		covered      bool
	}{
		"no fix":        {},
		"not affected":  {fixedVersion: "0"},
		"fix available": {fixedVersion: "1.14.2-r5", covered: true},
	} {
		t.Run(name, func(t *testing.T) {
			validator := newBundleValidation(nil, nil)
			validator.nvdIDs[advisoryID] = true
			require.NoError(t, validator.recordVulnerability(t.Context(), "alpine.json.zst", &claircore.Vulnerability{
				Name:           advisoryID,
				Package:        &claircore.Package{Name: "nginx"},
				Dist:           &claircore.Distribution{DID: "alpine", VersionID: "3.9"},
				FixedInVersion: fixture.fixedVersion,
			}))
			if fixture.covered {
				assert.NoError(t, validator.checkNginxCoverage())
			} else {
				assert.EqualError(t, validator.checkNginxCoverage(), "missing Alpine 3.9 nginx fix")
			}
		})
	}
}
