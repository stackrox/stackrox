package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/Masterminds/semver"
	"github.com/quay/claircore"
	"github.com/quay/claircore/alpine"
	"github.com/quay/claircore/aws"
	"github.com/quay/claircore/debian"
	"github.com/quay/claircore/gobin"
	"github.com/quay/claircore/java"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/quay/claircore/oracle"
	"github.com/quay/claircore/photon"
	"github.com/quay/claircore/rhel"
	"github.com/quay/claircore/rhel/rhcc"
	"github.com/quay/claircore/toolkit/types"
	"github.com/quay/claircore/ubuntu"
)

var (
	rhelRelease = regexp.MustCompile(`^el[0-9]+$`)
	// The fixtures name these binary subpackages, which are matched using
	// advisories published for their native source packages.
	fixtureSourcePackages = map[string]map[string]string{
		"alpine:3.16": {"openssl": "libssl1.1"},
		"alpine:3.17": {"nghttp2": "nghttp2-libs"},
		"rhel:8":      {"nodejs": "nodejs-full-i18n"},
	}
)

type fixtureIdentity struct {
	id, scope, pkg string
}

type fixtureFinding struct {
	id, scope, pkg, image, version, arch string
}

type bundleValidation struct {
	required  idSet
	qaMatches idSet
	nginxIDs  idSet
	nvdIDs    idSet
	unmatched map[fixtureIdentity][]fixtureFinding
}

func validateBundle(ctx context.Context, path string, config selectionConfig) error {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("opening generated bundle: %w", err)
	}
	defer func() { _ = archive.Close() }()

	expected, err := loadFixtureFindings(config.fixturePath)
	if err != nil {
		return err
	}
	validation := newBundleValidation(expected, config.testIDs)
	for _, member := range archive.File {
		if err := validation.readSource(ctx, member); err != nil {
			return err
		}
	}
	return validation.checkCoverage()
}

func newBundleValidation(expected map[fixtureFinding]struct{}, testIDs idSet) *bundleValidation {
	validation := &bundleValidation{
		required:  newIDSet(requiredMemberNames()...),
		qaMatches: newIDSet(),
		nginxIDs:  newIDSet(),
		nvdIDs:    newIDSet(),
		unmatched: make(map[fixtureIdentity][]fixtureFinding),
	}
	for finding := range expected {
		key := fixtureIdentity{finding.id, finding.scope, finding.pkg}
		validation.unmatched[key] = append(validation.unmatched[key], finding)
	}
	for _, id := range qaIDs {
		if testIDs[id] {
			validation.qaMatches[id] = false
		}
	}
	return validation
}

func (v *bundleValidation) readSource(ctx context.Context, member *zip.File) error {
	name := member.Name
	if strings.Contains(name, "synthetic") {
		return fmt.Errorf("generated bundle contains a synthetic source")
	}
	if !v.required[name] {
		return fmt.Errorf("generated bundle contains an unexpected or duplicate source: %s", name)
	}
	delete(v.required, name)
	var present bool
	err := readMember(ctx, member, func(_ *driver.UpdateOperation, vuln *claircore.Vulnerability, enrichment *driver.EnrichmentRecord) error {
		present = true
		if name == "nvd.json.zst" && enrichment != nil && len(enrichment.Enrichment) != 0 {
			return v.recordNVDEnrichment(enrichment)
		}
		if vuln == nil || vuln.Package == nil {
			return nil
		}
		return v.recordVulnerability(ctx, name, vuln)
	})
	if err != nil {
		return fmt.Errorf("validating generated source %s: %w", name, err)
	}
	if !present {
		return fmt.Errorf("generated bundle source is empty: %s", name)
	}
	return nil
}

func (v *bundleValidation) recordNVDEnrichment(enrichment *driver.EnrichmentRecord) error {
	var entry struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(enrichment.Enrichment, &entry); err != nil {
		return fmt.Errorf("decoding NVD enrichment: %w", err)
	}
	v.nvdIDs[entry.ID] = true
	return nil
}

func (v *bundleValidation) recordVulnerability(ctx context.Context, member string, vuln *claircore.Vulnerability) error {
	pkg := vuln.Package.Name
	if member == "alpine.json.zst" && pkg == "nginx" && vuln.Dist != nil &&
		vuln.Dist.DID == "alpine" && vuln.Dist.VersionID == alpineDistroVersion && vuln.FixedInVersion != "" {
		v.nginxIDs[vuln.Name] = true
	}
	if vuln.Invert {
		return nil
	}
	scope := vulnerabilityScope(vuln)
	binary := fixtureSourcePackages[scope][pkg]
	var matchErr error
	vulnerabilityIDs(vuln, func(id string) {
		if _, want := v.qaMatches[id]; want {
			v.qaMatches[id] = true
		}
		if matchErr != nil {
			return
		}
		matchErr = v.matchFindings(ctx, fixtureIdentity{id, scope, pkg}, vuln)
		if matchErr == nil {
			matchErr = v.matchFindings(ctx, fixtureIdentity{id, scope, binary}, vuln)
		}
	})
	return matchErr
}

func (v *bundleValidation) matchFindings(ctx context.Context, key fixtureIdentity, vuln *claircore.Vulnerability) error {
	findings := v.unmatched[key]
	if len(findings) == 0 {
		return nil
	}
	unmatched := findings[:0]
	for _, finding := range findings {
		matched, err := finding.matchesVersion(ctx, vuln)
		if err != nil {
			return fmt.Errorf("checking %s for %s version %s in %s: %w", key.id, key.pkg, finding.version, finding.image, err)
		}
		if !matched {
			unmatched = append(unmatched, finding)
		}
	}
	if len(unmatched) == 0 {
		delete(v.unmatched, key)
	} else {
		v.unmatched[key] = unmatched
	}
	return nil
}

func (v *bundleValidation) checkCoverage() error {
	for _, name := range requiredMemberNames() {
		if v.required[name] {
			return fmt.Errorf("generated bundle is missing required source: %s", name)
		}
	}
	for _, id := range additionalIDs {
		if !v.nvdIDs[id] {
			return fmt.Errorf("missing required NVD enrichment: %s", id)
		}
	}
	if err := v.checkNginxCoverage(); err != nil {
		return err
	}
	if len(v.unmatched) != 0 {
		return v.missingFindingsError()
	}
	for _, id := range qaIDs {
		matched, want := v.qaMatches[id]
		if !want {
			continue
		}
		if !matched {
			return fmt.Errorf("missing QA vulnerability: %s", id)
		}
		if !v.nvdIDs[id] {
			return fmt.Errorf("missing QA enrichment: %s", id)
		}
	}
	return nil
}

func (v *bundleValidation) checkNginxCoverage() error {
	if len(v.nginxIDs) == 0 {
		return fmt.Errorf("missing Alpine 3.9 nginx fix")
	}
	for id := range v.nginxIDs {
		if v.nvdIDs[id] {
			return nil
		}
	}
	return fmt.Errorf("missing NVD enrichment for an Alpine 3.9 nginx fix")
}

func (v *bundleValidation) missingFindingsError() error {
	var missing []string
	for _, findings := range v.unmatched {
		for _, finding := range findings {
			missing = append(missing, strings.Join([]string{finding.id, finding.scope, finding.pkg, finding.version, finding.image}, "\t"))
		}
	}
	slices.Sort(missing)
	return fmt.Errorf("missing Scanner test findings (advisory, distribution or repository, package):\n%s", strings.Join(missing, "\n"))
}

// The distribution or repository and package identity have already been
// checked. Apply the same version predicates as Matcher to the fixture version.
func (f fixtureFinding) matchesVersion(ctx context.Context, vuln *claircore.Vulnerability) (bool, error) {
	// The matcher's package query accepts the source name only for
	// source-package advisories. It then compares the installed binary version.
	if f.pkg != vuln.Package.Name && vuln.Package.Kind != types.SourcePackage {
		return false, nil
	}
	if f.version == "" {
		// Small generator fixtures can exercise selection without package versions.
		return true, nil
	}
	if f.scope == "go" {
		version, err := gobin.ParseVersion(f.version)
		if err != nil {
			return false, fmt.Errorf("parsing Go version %q: %w", f.version, err)
		}
		return vuln.Range.Contains(&version), nil
	}
	if f.scope == "npm" {
		parsed, err := semver.NewVersion(f.version)
		if err != nil {
			return false, fmt.Errorf("parsing npm version %q: %w", f.version, err)
		}
		version := claircore.FromSemver(parsed)
		return vuln.Range.Contains(&version), nil
	}
	record := &claircore.IndexRecord{
		Package:      &claircore.Package{Name: f.pkg, Version: f.version, Arch: f.arch},
		Distribution: vuln.Dist,
		Repository:   vuln.Repo,
	}
	distro, _, _ := strings.Cut(f.scope, ":")
	var matcher driver.Matcher
	switch distro {
	case "maven":
		matcher = &java.Matcher{}
	case "alpine":
		matcher = &alpine.Matcher{}
	case "ubuntu":
		matcher = &ubuntu.Matcher{}
	case "debian":
		matcher = &debian.Matcher{}
	case "amzn":
		matcher = &aws.Matcher{}
	case "ol":
		matcher = &oracle.Matcher{}
	case "photon":
		matcher = &photon.Matcher{}
	case "rhel":
		// Fixture scope already constrains the RHEL stream. Use the
		// advisory CPE as context for its matcher to compare the version.
		if vuln.Repo != nil {
			repo := *vuln.Repo
			advisory := *vuln
			advisory.Repo = &repo
			vuln = &advisory
			record.Repository = &repo
		}
		if rhcc.Matcher.Filter(record) {
			matcher = rhcc.Matcher
		} else {
			matcher = &rhel.Matcher{}
		}
	default:
		return false, fmt.Errorf("unsupported Scanner fixture scope %q", f.scope)
	}
	if !matcher.Filter(record) {
		return false, nil
	}
	affected, err := matcher.Vulnerable(ctx, record, vuln)
	if err != nil {
		return false, fmt.Errorf("matching %s advisory %q: %w", f.scope, vuln.Name, err)
	}
	return affected, nil
}

type scannerFixture struct {
	Image          string `json:"image"`
	Namespace      string `json:"namespace"`
	DisabledReason string `json:"disabled_reason"`
	Features       []struct {
		Name            string
		Version         string
		Arch            string
		Location        string
		Vulnerabilities []struct{ Name string }
	} `json:"expected_features"`
}

func loadFixtureFindings(path string) (map[fixtureFinding]struct{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading Scanner test cases: %w", err)
	}
	var fixtures []scannerFixture
	if err := json.Unmarshal(data, &fixtures); err != nil {
		return nil, fmt.Errorf("parsing Scanner test cases: %w", err)
	}
	expected := make(map[fixtureFinding]struct{})
	for _, fixture := range fixtures {
		if fixture.DisabledReason == "" {
			fixture.addFindings(expected)
		}
	}
	return expected, nil
}

func (f scannerFixture) addFindings(expected map[fixtureFinding]struct{}) {
	for _, feature := range f.Features {
		scope := fixtureScope(f.Namespace, feature.Location)
		for _, finding := range feature.Vulnerabilities {
			if isHistoricalFinding(f.Image, scope, feature.Name, feature.Version, finding.Name) {
				continue
			}
			expected[fixtureFinding{
				id: finding.Name, scope: scope, pkg: feature.Name,
				image: f.Image, version: feature.Version, arch: feature.Arch,
			}] = struct{}{}
		}
	}
}

func fixtureScope(namespace, location string) string {
	detector, _, _ := strings.Cut(location, ":")
	switch detector {
	case "jar", "maven":
		return "maven"
	case "nodejs":
		return "npm"
	case "go":
		return "go"
	default:
		return namespace
	}
}

func vulnerabilityScope(v *claircore.Vulnerability) string {
	if v.Dist != nil {
		return v.Dist.DID + ":" + v.Dist.VersionID
	}
	if v.Repo == nil {
		return ""
	}
	repo := v.Repo.Name
	cpe := strings.Split(repo, ":")
	if len(cpe) < 6 || cpe[0] != "cpe" || cpe[1] != "2.3" || cpe[3] != "redhat" {
		return repo
	}
	if len(cpe) > 7 && rhelRelease.MatchString(cpe[7]) {
		return "rhel:" + strings.TrimPrefix(cpe[7], "el")
	}
	if cpe[4] == "enterprise_linux" || strings.HasPrefix(cpe[4], "rhel_") {
		version, _, _ := strings.Cut(cpe[5], ".")
		return "rhel:" + version
	}
	return repo
}
