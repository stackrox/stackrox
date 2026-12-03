package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unique"

	"github.com/quay/claircore"
	"github.com/quay/claircore/libvuln/driver"
)

const (
	alpineDistroVersion = "3.9"
	identityPattern     = `CVE-[0-9]{4}-[0-9]+|RH[BS]A-[0-9]{4}:[0-9]+|ALAS[0-9]*-[0-9]{4}-[0-9]+`
)

type selectionMode int

const (
	selectVulnerabilities selectionMode = iota
	selectPackages
	selectAlpinePackages
	selectAllVulnerabilities
	selectEnrichment
)

var (
	identities      = regexp.MustCompile(identityPattern + `|GO-[0-9]{4}-[0-9]+|GHSA-[a-z0-9-]+`)
	linkIdentities  = regexp.MustCompile(identityPattern)
	memberSelection = []struct {
		name string
		mode selectionMode
	}{
		{"alpine.json.zst", selectAlpinePackages},
		{"debian.json.zst", selectVulnerabilities},
		{"ubuntu.json.zst", selectPackages},
		{"osv.json.zst", selectPackages},
		{"manual.json.zst", selectAllVulnerabilities},
		{"rhel-vex.json.zst", selectVulnerabilities},
		{"aws.json.zst", selectVulnerabilities},
		{"oracle.json.zst", selectVulnerabilities},
		{"photon.json.zst", selectVulnerabilities},
		{"stackrox-rhel-csaf.json.zst", selectEnrichment},
		{"nvd.json.zst", selectEnrichment},
	}
	alpinePackages = newIDSet("busybox", "freetype", "libgcrypt", "libjpeg-turbo", "libpng", "libxml2", "libxslt", "musl", "nginx", "pcre")
	additionalIDs  = []string{"CVE-2017-7529", "CVE-2018-16843", "CVE-2018-16844", "CVE-2018-16845",
		"CVE-2019-9511", "CVE-2019-9513", "CVE-2019-9516", "CVE-2019-20372"}
	qaIDs = []string{"CVE-2017-5638", "CVE-2025-15467", "CVE-2021-33910", "CVE-2023-4911", "CVE-2025-11468", "CVE-2022-3219"}
)

type idSet map[string]bool

type packageSelection struct {
	Distributions map[string]idSet `json:"distributions"`
	Repositories  map[string]idSet `json:"repositories"`
}

type selectionConfig struct {
	testIDs     idSet
	packages    packageSelection
	fixturePath string
}

func loadSelection() (selectionConfig, error) {
	packagePath := os.Getenv("CI_MINIMAL_PACKAGE_SELECTION")
	if packagePath == "" {
		packagePath = "scanner/updater/ci/qa-packages.json"
	}
	fixturePath := os.Getenv("CI_MINIMAL_SCANNER_TEST_CASES")
	if fixturePath == "" {
		fixturePath = "scanner/e2etests/testdata/image_tests.json"
	}
	paths := []string{fixturePath, "qa-tests-backend/src/test/groovy"}
	if configured := os.Getenv("CI_MINIMAL_TEST_CVE_PATHS"); configured != "" {
		paths = filepath.SplitList(configured)
	}
	config := selectionConfig{testIDs: make(idSet), fixturePath: fixturePath}
	data, err := os.ReadFile(packagePath)
	if err != nil {
		return selectionConfig{}, fmt.Errorf("reading package selection: %w", err)
	}
	if err := json.Unmarshal(data, &config.packages); err != nil {
		return selectionConfig{}, fmt.Errorf("parsing package selection: %w", err)
	}
	if config.packages.Distributions == nil || config.packages.Repositories == nil {
		return selectionConfig{}, fmt.Errorf("package selection must define distributions and repositories")
	}

	for _, path := range paths {
		err := filepath.WalkDir(path, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("reading corpus file %q: %w", path, err)
			}
			for _, id := range identities.FindAll(data, -1) {
				config.testIDs[string(id)] = true
			}
			return nil
		})
		if err != nil {
			return selectionConfig{}, fmt.Errorf("reading vulnerability test corpus: %w", err)
		}
	}
	return config, nil
}

func buildBundle(ctx context.Context, source *zip.Reader, output io.Writer, revision time.Time, config selectionConfig) error {
	names := requiredMemberNames()
	members, err := readSourceMembers(source, names)
	if err != nil {
		return err
	}
	enrichmentIDs := newIDSet(additionalIDs...)
	maps.Copy(enrichmentIDs, config.testIDs)
	modes := make(map[string]selectionMode, len(memberSelection))
	for _, member := range memberSelection {
		modes[member.name] = member.mode
	}
	return writeArchive(ctx, output, revision, names, func(name string, emit recordConsumer) error {
		mode := modes[name]
		member := members[name]
		var rhelIDs idSet
		if name == "rhel-vex.json.zst" {
			// The second pass keeps all matching CVE records for advisory hits,
			// including unaffected ranges with no advisory link.
			rhelIDs = make(idSet)
			if err := readMember(ctx, member, func(_ *driver.UpdateOperation, vuln *claircore.Vulnerability, _ *driver.EnrichmentRecord) error {
				if config.keepVulnerability(vuln, mode) {
					vulnerabilityIDs(vuln, func(id string) { rhelIDs[id] = true })
				}
				return nil
			}); err != nil {
				return err
			}
		}
		var retained bool
		err := readMember(ctx, member, func(op *driver.UpdateOperation, vuln *claircore.Vulnerability, enrichment *driver.EnrichmentRecord) error {
			var keep bool
			switch {
			case mode == selectEnrichment:
				keep = enrichment != nil && slices.ContainsFunc(enrichment.Tags, func(tag string) bool { return enrichmentIDs[tag] })
			case rhelIDs != nil:
				keep = vuln != nil && vuln.Package != nil && vuln.Package.Name != "" &&
					(rhelIDs[vuln.Name] || config.packages.contains(vuln))
			default:
				keep = config.keepVulnerability(vuln, mode)
			}
			if !keep {
				return nil
			}
			retained = true
			if vuln != nil {
				vulnerabilityIDs(vuln, func(id string) { enrichmentIDs[id] = true })
			}
			return emit(op, vuln, enrichment)
		})
		if err != nil {
			return err
		}
		if !retained {
			return fmt.Errorf("required selection is empty: %s", name)
		}
		return nil
	})
}

func requiredMemberNames() []string {
	names := make([]string, 0, len(memberSelection))
	for _, member := range memberSelection {
		names = append(names, member.name)
	}
	return names
}

func (c selectionConfig) keepVulnerability(v *claircore.Vulnerability, mode selectionMode) bool {
	if v == nil || v.Package == nil || v.Package.Name == "" {
		return false
	}
	if mode == selectAllVulnerabilities {
		return true
	}
	if mode == selectPackages || mode == selectAlpinePackages {
		if c.packages.contains(v) {
			return true
		}
		if mode == selectAlpinePackages && v.Dist != nil && v.Dist.DID == "alpine" &&
			v.Dist.VersionID == alpineDistroVersion && alpinePackages[v.Package.Name] {
			return true
		}
	}
	firstWord, _, _ := strings.Cut(v.Name, " ")
	return c.testIDs[v.Name] || c.testIDs[firstWord] ||
		slices.ContainsFunc(v.Aliases, func(alias claircore.Alias) bool { return c.testIDs[aliasID(alias)] }) ||
		slices.ContainsFunc(linkIdentities.FindAllString(v.Links, -1), func(id string) bool { return c.testIDs[id] })
}

func (p packageSelection) contains(v *claircore.Vulnerability) bool {
	dist := "/"
	var repo string
	if v.Dist != nil {
		dist = v.Dist.DID + "/" + v.Dist.VersionID
	}
	if v.Repo != nil {
		repo = v.Repo.Name
	}
	return p.Distributions[dist][v.Package.Name] || p.Repositories[repo][v.Package.Name]
}

func vulnerabilityIDs(v *claircore.Vulnerability, accept func(string)) {
	for _, field := range []string{v.Name, v.Links, aliasID(v.Self)} {
		for _, id := range identities.FindAllString(field, -1) {
			accept(id)
		}
	}
	for _, alias := range v.Aliases {
		for _, id := range identities.FindAllString(aliasID(alias), -1) {
			accept(id)
		}
	}
}

func aliasID(alias claircore.Alias) string {
	if alias.Space == (unique.Handle[string]{}) {
		return "-" + alias.Name
	}
	return alias.Space.Value() + "-" + alias.Name
}

func newIDSet(ids ...string) idSet {
	result := make(idSet, len(ids))
	for _, id := range ids {
		result[id] = true
	}
	return result
}
