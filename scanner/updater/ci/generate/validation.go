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

	"github.com/quay/claircore"
	"github.com/quay/claircore/libvuln/driver"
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

type fixtureFinding struct {
	id, scope, pkg string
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
	required := newIDSet(requiredMemberNames()...)
	qaMatches := newIDSet()
	for _, id := range qaIDs {
		if config.testIDs[id] {
			qaMatches[id] = false
		}
	}
	nginxIDs := newIDSet()
	nvdIDs := newIDSet()

	for _, member := range archive.File {
		name := member.Name
		if strings.Contains(name, "synthetic") {
			return fmt.Errorf("generated bundle contains a synthetic source")
		}
		if !required[name] {
			return fmt.Errorf("generated bundle contains an unexpected or duplicate source: %s", name)
		}
		delete(required, name)
		var present bool
		err := readMember(ctx, member, func(_ *driver.UpdateOperation, vuln *claircore.Vulnerability, enrichment *driver.EnrichmentRecord) error {
			present = true
			if name == "nvd.json.zst" && enrichment != nil && len(enrichment.Enrichment) != 0 {
				var entry struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(enrichment.Enrichment, &entry); err != nil {
					return fmt.Errorf("decoding NVD enrichment: %w", err)
				}
				nvdIDs[entry.ID] = true
			}
			if vuln == nil || vuln.Package == nil {
				return nil
			}
			if name == "alpine.json.zst" && vuln.Package.Name == "nginx" && vuln.Dist != nil &&
				vuln.Dist.DID == "alpine" && vuln.Dist.VersionID == alpineDistroVersion && vuln.FixedInVersion != "" {
				nginxIDs[vuln.Name] = true
			}
			if vuln.Invert {
				return nil
			}
			scope := vulnerabilityScope(vuln)
			vulnerabilityIDs(vuln, func(id string) {
				if _, want := qaMatches[id]; want {
					qaMatches[id] = true
				}
				delete(expected, fixtureFinding{id, scope, vuln.Package.Name})
				if binary := fixtureSourcePackages[scope][vuln.Package.Name]; binary != "" {
					delete(expected, fixtureFinding{id, scope, binary})
				}
			})
			return nil
		})
		if err != nil {
			return fmt.Errorf("validating generated source %s: %w", name, err)
		}
		if !present {
			return fmt.Errorf("generated bundle source is empty: %s", name)
		}
	}

	for _, name := range requiredMemberNames() {
		if required[name] {
			return fmt.Errorf("generated bundle is missing required source: %s", name)
		}
	}
	for _, id := range additionalIDs {
		if !nvdIDs[id] {
			return fmt.Errorf("missing required NVD enrichment: %s", id)
		}
	}
	if len(nginxIDs) == 0 {
		return fmt.Errorf("missing Alpine 3.9 nginx fix")
	}
	var nginxEnriched bool
	for id := range nginxIDs {
		if nvdIDs[id] {
			nginxEnriched = true
			break
		}
	}
	if !nginxEnriched {
		return fmt.Errorf("missing NVD enrichment for an Alpine 3.9 nginx fix")
	}
	if len(expected) != 0 {
		missing := make([]string, 0, len(expected))
		for finding := range expected {
			missing = append(missing, strings.Join([]string{finding.id, finding.scope, finding.pkg}, "\t"))
		}
		slices.Sort(missing)
		return fmt.Errorf("missing Scanner test findings (advisory, distribution or repository, package):\n%s", strings.Join(missing, "\n"))
	}
	for _, id := range qaIDs {
		if matched, want := qaMatches[id]; want {
			if !matched {
				return fmt.Errorf("missing QA vulnerability: %s", id)
			}
			if !nvdIDs[id] {
				return fmt.Errorf("missing QA enrichment: %s", id)
			}
		}
	}
	return nil
}

func loadFixtureFindings(path string) (map[fixtureFinding]struct{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading Scanner test cases: %w", err)
	}
	var fixtures []struct {
		Namespace      string `json:"namespace"`
		DisabledReason string `json:"disabled_reason"`
		Features       []struct {
			Name            string
			Location        string
			Vulnerabilities []struct{ Name string }
		} `json:"expected_features"`
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		return nil, fmt.Errorf("parsing Scanner test cases: %w", err)
	}
	expected := make(map[fixtureFinding]struct{})
	for _, fixture := range fixtures {
		if fixture.DisabledReason != "" {
			continue
		}
		for _, feature := range fixture.Features {
			scope := fixture.Namespace
			detector, _, _ := strings.Cut(feature.Location, ":")
			switch detector {
			case "jar", "maven":
				scope = "maven"
			case "nodejs":
				scope = "npm"
			case "go":
				scope = "go"
			}
			for _, finding := range feature.Vulnerabilities {
				expected[fixtureFinding{finding.Name, scope, feature.Name}] = struct{}{}
			}
		}
	}
	return expected, nil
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
