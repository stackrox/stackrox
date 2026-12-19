package scannerv4

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	rheljava "github.com/quay/claircore/rhel/java"
	"github.com/quay/claircore/rhel/rhcc"

	v4 "github.com/stackrox/rox/generated/internalapi/scanner/v4"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/clair"
	"github.com/stackrox/rox/pkg/cvss"
	"github.com/stackrox/rox/pkg/cvss/cvssv2"
	"github.com/stackrox/rox/pkg/cvss/cvssv3"
	"github.com/stackrox/rox/pkg/errorhelpers"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/utils"
)

const (
	// vulnDataSourceDelimiter separates the parts of a vuln's datasource.
	// IMPORTANT: This delimiter was chosen because it does not appear in any known
	// Claircore or StackRox updater names.
	vulnDataSourceDelimiter = "::"
	// redHatVEXUpdaterName identifies vulnerabilities from Claircore's Red Hat VEX updater.
	redHatVEXUpdaterName = "rhel-vex"
	// osvGoUpdaterName identifies vulnerabilities from Claircore's OSV.dev Go updater.
	osvGoUpdaterName = "osv/go"
)

// digitSegment matches contiguous runs of digits for numeric segment comparisons.
var digitSegment = regexp.MustCompile(`\d+`)

func imageScan(metadata *storage.ImageMetadata, report *v4.VulnerabilityReport, scannerVersion string) *storage.ImageScan {
	layerSHAToIndex := clair.BuildSHAToIndexMap(metadata)
	filterRedHatLayerVulns := features.ScannerV4RedHatLayers.Enabled()
	if filterRedHatLayerVulns {
		filterRedHatLayerVulnerabilities(report, layerSHAToIndex)
	}
	if features.ScannerV4RedHatVEXNotAffected.Enabled() {
		filterNotAffectedVulnerabilities(report, layerSHAToIndex)
	}
	if features.ScannerV4SuppressOSVWithRedHatVEX.Enabled() {
		filterOSVSupersededByRedHatVEX(report, layerSHAToIndex)
	}
	// filterRedHatLayerVulnerabilities already drops osv/go findings in these
	// layers, so skip the dedicated filter when it ran to avoid useless additional processing
	if !filterRedHatLayerVulns && features.ScannerV4SuppressGoOSVInRedHatLayers.Enabled() {
		filterRedHatLayerGoOSVVulnerabilities(report, layerSHAToIndex)
	}

	scan := &storage.ImageScan{
		ScannerVersion:  scannerVersion,
		ScanTime:        protocompat.TimestampNow(),
		OperatingSystem: os(report),
		Components:      componentsWithLayerMap(metadata, report, layerSHAToIndex),
		Notes:           notes(report),
	}

	return scan
}

func componentsWithLayerMap(metadata *storage.ImageMetadata, report *v4.VulnerabilityReport, layerSHAToIndex map[string]int32) []*storage.EmbeddedImageScanComponent {
	pkgs := packagesByID(report.GetContents())
	// Filter out packages that should not become user-facing components.
	// Unreferenced source packages are kept defensively.
	dedupe := features.ScannerV4Dedupe.Enabled()
	var referencedSourceIDs set.StringSet
	if dedupe {
		referencedSourceIDs = set.NewStringSet()
		for _, pkg := range pkgs {
			if pkg.GetKind() != "binary" {
				continue
			}
			if srcID := pkg.GetSource().GetId(); srcID != "" {
				referencedSourceIDs.Add(srcID)
			}
		}
	}

	components := make([]*storage.EmbeddedImageScanComponent, 0, len(pkgs))
	for id, pkg := range pkgs {
		if dedupe {
			switch pkg.GetKind() {
			case "ancestry":
				continue
			case "source":
				if referencedSourceIDs.Contains(id) {
					continue
				}
			}
		}
		vulnIDs := report.GetPackageVulnerabilities()[id].GetValues()

		var (
			source   storage.SourceType
			location string
			layerIdx *storage.EmbeddedImageScanComponent_LayerIndex
		)
		env := environment(report, id)
		if env != nil {
			source, location = packageSourceAndLocation(env.GetPackageDb(), report, id)
			layerIdx = layerIndex(layerSHAToIndex, env)
		}

		component := &storage.EmbeddedImageScanComponent{
			Name:         pkg.GetName(),
			Version:      pkg.GetVersion(),
			Architecture: pkg.GetArch(),
			Vulns:        vulnerabilities(report.GetVulnerabilities(), vulnIDs, envOS(env, report), pkg.GetFixedInVersion()),
			FixedBy:      pkg.GetFixedInVersion(),
			Source:       source,
			Location:     location,
		}
		// DO NOT BLINDLY SET THIS INSIDE THE STRUCT DECLARATION DIRECTLY ABOVE.
		// IF layerIdx IS nil, IT DOES NOT MEAN HasLayerIndex WILL BE THE SAME nil.
		// GO CAN SOMETIMES BE ANNOYING AND nil DOES NOT ALWAYS EQUAL nil.
		// IT IS MUCH SAFER TO ONLY SET HasLayerIndex TO layerIdx WHEN WE KNOW FOR
		// SURE layerIdx != nil!!!
		//
		// See https://go.dev/doc/faq#nil_error for an explanation about this.
		// For this particular use-case, layerIdx is a pointer to a struct
		// which implements the interface. Therefore,
		// even if layerIdx is set to nil, it still of type
		// *storage.EmbeddedImageScanComponent_LayerIndex.
		// HasLayerIndex is an interface type, and, according to the docs,
		// this will only be nil if both the type and value are unset.
		// If we always set HasLayerIndex to layerIdx, then
		// it will never be nil, as layerIdx always has a type.
		if layerIdx != nil {
			component.HasLayerIndex = layerIdx
		}

		components = append(components, component)
	}

	return components
}

// envOS will return the operating system name and version associated with an
// environment.
func envOS(env *v4.Environment, report *v4.VulnerabilityReport) string {
	if env == nil {
		return ""
	}

	dists := distributions(report)
	dist, ok := dists[env.GetDistributionId()]
	if !ok || dist.GetDid() == "" || dist.GetVersionId() == "" {
		return ""
	}

	return dist.GetDid() + ":" + dist.GetVersionId()
}

// packagesByID returns the current package map, falling back to the deprecated
// package list when the map is empty.
func packagesByID(contents *v4.Contents) map[string]*v4.Package {
	packages := contents.GetPackages()
	if len(packages) > 0 {
		return packages
	}

	packages = make(map[string]*v4.Package, len(contents.GetPackagesDEPRECATED()))
	for _, pkg := range contents.GetPackagesDEPRECATED() {
		packages[pkg.GetId()] = pkg
	}
	return packages
}

// environmentList returns the *v4.Environment_List associated with the given
// package ID, falling back to the deprecated environments map if the
// current one is unset.
func environmentList(report *v4.VulnerabilityReport, id string) *v4.Environment_List {
	environments := report.GetContents().GetEnvironments()
	if environments == nil {
		// Fallback to deprecated environments.
		environments = report.GetContents().GetEnvironmentsDEPRECATED()
	}
	return environments[id]
}

func environment(report *v4.VulnerabilityReport, id string) *v4.Environment {
	envs := environmentList(report, id).GetEnvironments()
	if len(envs) > 0 {
		// Just use the first environment.
		// It is possible there are multiple environments associated with this package;
		// however, for our purposes, we only need the first one,
		// as the layer index and package DB will always be the same between different environments.
		// Quay does this, too: https://github.com/quay/quay/blob/v3.10.3/data/secscan_model/secscan_v4_model.py#L583
		return envs[0]
	}

	return nil
}

// packageHasRepositoryKey reports whether pkgID is associated, via any of
// its Environment entries, with a Repository whose Key matches key.
func packageHasRepositoryKey(report *v4.VulnerabilityReport, pkgID, key string) bool {
	repos := report.GetContents().GetRepositories()
	for _, env := range environmentList(report, pkgID).GetEnvironments() {
		for _, repoID := range env.GetRepositoryIds() {
			if repos[repoID].GetKey() == key {
				return true
			}
		}
	}
	return false
}

// packageSourceAndLocation identifies Red Hat Java SBOM packages using their
// repository association before falling back to package DB prefix parsing.
func packageSourceAndLocation(packageDB string, report *v4.VulnerabilityReport, pkgID string) (storage.SourceType, string) {
	path, ok := strings.CutPrefix(packageDB, "sbom:")
	if ok && packageHasRepositoryKey(report, pkgID, rheljava.RepositoryKey) {
		return storage.SourceType_JAVA, path
	}
	return ParsePackageDB(packageDB)
}

// ParsePackageDB parses the given packageDB into its source type + filepath.
func ParsePackageDB(packageDB string) (storage.SourceType, string) {
	prefix, path, found := strings.Cut(packageDB, ":")
	if !found {
		// All currently know language packages have a prefix, so this must be an OS package.
		return storage.SourceType_OS, packageDB
	}

	switch prefix {
	case "go":
		return storage.SourceType_GO, path
	case "file", "jar", "maven":
		return storage.SourceType_JAVA, path
	case "nodejs":
		return storage.SourceType_NODEJS, path
	case "python":
		return storage.SourceType_PYTHON, path
	case "ruby":
		return storage.SourceType_RUBY, path
	case "bdb", "sqlite", "ndb":
		// RPM databases are prefixed with the DB kind.
		return storage.SourceType_OS, path
	default:
		// ":" is a valid character in a file path.
		// We could not identify a known prefix, so just return the entire path.
		return storage.SourceType_OS, packageDB
	}
}

func layerIndex(layerSHAToIndex map[string]int32, env *v4.Environment) *storage.EmbeddedImageScanComponent_LayerIndex {
	idx, ok := layerSHAToIndex[env.GetIntroducedIn()]
	if !ok {
		return nil
	}

	return &storage.EmbeddedImageScanComponent_LayerIndex{
		LayerIndex: idx,
	}
}

func vulnerabilities(vulnerabilities map[string]*v4.VulnerabilityReport_Vulnerability, ids []string, envOS string, pkgFixedByVersion string) []*storage.EmbeddedVulnerability {
	if len(vulnerabilities) == 0 || len(ids) == 0 {
		return nil
	}

	dedupe := features.ScannerV4Dedupe.Enabled()

	vulns := make([]*storage.EmbeddedVulnerability, 0, len(ids))
	uniqueVulns := set.NewStringSet()
	var cveNameToIdx map[string]int
	if dedupe {
		cveNameToIdx = make(map[string]int, len(ids))
	}

	for _, id := range ids {
		if !uniqueVulns.Add(id) {
			// Already saw this vulnerability, so ignore it.
			continue
		}

		ccVuln, ok := vulnerabilities[id]
		if !ok {
			log.Debugf("vuln ID %q from PackageVulnerabilities not found in Vulnerabilities, skipping", id)
			continue
		}

		name := ccVuln.GetName()

		// Multiple Scanner V4 vulns from different sources can share the
		// same CVE identifier. Merge duplicates into a single entry.
		if dedupe && name != "" {
			if idx, exists := cveNameToIdx[name]; exists {
				candidate := buildEmbeddedVulnerability(ccVuln, envOS)
				mergeFixFields(vulns[idx], candidate, pkgFixedByVersion)
				mergeScoringFields(vulns[idx], candidate)
				continue
			}
			cveNameToIdx[name] = len(vulns)
		}

		vulns = append(vulns, buildEmbeddedVulnerability(ccVuln, envOS))
	}

	return vulns
}

// buildEmbeddedVulnerability converts a single v4 vulnerability into its
// storage representation, populating all fields from the v4 source.
func buildEmbeddedVulnerability(ccVuln *v4.VulnerabilityReport_Vulnerability, envOS string) *storage.EmbeddedVulnerability {
	// TODO(ROX-20355): Populate last modified once the API is available.
	vuln := &storage.EmbeddedVulnerability{
		Cve:      ccVuln.GetName(),
		Advisory: advisory(ccVuln.GetAdvisory()),
		Summary:  ccVuln.GetDescription(),
		// TODO(ROX-26547)
		// The link field will be overwritten if preferred CVSS source is available
		Link:        link(ccVuln.GetLink()),
		PublishedOn: ccVuln.GetIssued(),
		// LastModified: ,
		VulnerabilityType:     storage.EmbeddedVulnerability_IMAGE_VULNERABILITY,
		Severity:              normalizedSeverity(ccVuln.GetNormalizedSeverity()),
		Epss:                  epss(ccVuln.GetEpssMetrics()),
		Exploit:               cisaKevExploit(ccVuln),
		CisaKev:               cisaKevEnabled(ccVuln),
		FixAvailableTimestamp: ccVuln.GetFixedDate(),
		Datasource:            vulnDataSource(ccVuln, envOS),
		Origin:                vulnOrigin(ccVuln.GetUpdater()),
	}
	if err := setScoresAndScoreVersions(vuln, ccVuln.GetCvssMetrics()); err != nil {
		utils.Should(err)
	}
	maybeOverwriteSeverity(vuln)
	if ccVuln.GetFixedInVersion() != "" {
		vuln.SetFixedBy = &storage.EmbeddedVulnerability_FixedBy{
			FixedBy: ccVuln.GetFixedInVersion(),
		}
	}
	return vuln
}

// vulnDataSource builds a string that uniquely identifies a vulnerability's datasource.
// The datasource represents CVE uniqueness and can be used to associate a CVE with
// other data, such as fixed date.
//
// IMPORTANT: The datasource value MUST be treated as an opaque string because it contains
// the Claircore updater which is an 'internal' field with no guarantee it will be stable
// between releases - do not parse or extract components from it. It should only be used for:
//   - Equality comparisons
//   - Storage/retrieval as a database key
//
// For Red Hat vulns the product (repo, cpe, etc.) is also needed to uniquely represent the
// vuln which is NOT included in the returned datasource.
//
// Examples:
//   - OS vulnerabilities: "updater::os" (e.g., "debian-bookworm-updater::debian:12")
//   - Language vulnerabilities: "updater" (e.g., "osv/go", "nvd")
//
// When this format changes or ClairCore updater names change, a database migration may be required.
func vulnDataSource(ccVuln *v4.VulnerabilityReport_Vulnerability, os string) string {
	if ccVuln.GetUpdater() == "" {
		return ""
	}

	if os == "" {
		// ie: "osv/go", "nvd"
		return ccVuln.GetUpdater()
	}

	// ie: "debian/updater::debian:12", "ubuntu/updater/focal::ubuntu:20.04"
	return strings.Join([]string{
		ccVuln.GetUpdater(),
		os,
	}, vulnDataSourceDelimiter)
}

func advisory(advisory *v4.VulnerabilityReport_Advisory) *storage.Advisory {
	if advisory == nil {
		return nil
	}
	return &storage.Advisory{
		Name: advisory.GetName(),
		Link: advisory.GetLink(),
	}
}

func epss(epssDetail *v4.VulnerabilityReport_Vulnerability_EPSS) *storage.EPSS {
	if epssDetail == nil {
		return nil
	}
	return &storage.EPSS{
		EpssProbability: epssDetail.GetProbability(),
		EpssPercentile:  epssDetail.GetPercentile(),
	}
}

func exploit(e *v4.VulnerabilityReport_Vulnerability_CISAExploit) *storage.Exploit {
	if e == nil {
		return nil
	}
	return &storage.Exploit{
		DateAdded:                  e.GetDateAdded(),
		ShortDescription:           e.GetShortDescription(),
		RequiredAction:             e.GetRequiredAction(),
		DueDate:                    e.GetDueDate(),
		KnownRansomwareCampaignUse: e.GetKnownRansomwareCampaignUse(),
	}
}

func cisaKevExploit(ccVuln *v4.VulnerabilityReport_Vulnerability) *storage.Exploit {
	if !features.KnownExploitedVulnerabilities.Enabled() {
		return nil
	}
	return exploit(ccVuln.GetExploit())
}

func cisaKevEnabled(ccVuln *v4.VulnerabilityReport_Vulnerability) bool {
	return features.KnownExploitedVulnerabilities.Enabled() && ccVuln.GetExploit() != nil
}

func setScoresAndScoreVersions(vuln *storage.EmbeddedVulnerability, CVSSMetrics []*v4.VulnerabilityReport_Vulnerability_CVSS) error {
	if len(CVSSMetrics) == 0 {
		return nil
	}

	errList := errorhelpers.NewErrorList("failed to get CVSS Metrics")
	var scores []*storage.CVSSScore
	for _, cvss := range CVSSMetrics {
		score := &storage.CVSSScore{
			Source: CVSSSource(cvss.GetSource()),
			Url:    cvss.GetUrl(),
		}
		if cvss.GetV2() != nil {
			baseScore, cvssV2, v2Err := toCVSSV2Scores(cvss, vuln.GetCve())
			if v2Err == nil && cvssV2 != nil {
				score.CvssScore = &storage.CVSSScore_Cvssv2{Cvssv2: cvssV2}
				// CVSS metrics has maximum two entries, one from NVD, one from updater if available
				if len(CVSSMetrics) == 1 || (len(CVSSMetrics) > 1 && cvss.GetSource() != v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD) {
					vuln.CvssV2 = cvssV2.CloneVT()
					vuln.ScoreVersion = storage.EmbeddedVulnerability_V2
					vuln.Cvss = baseScore
					vuln.Link = cvss.GetUrl()
				}
			} else {
				errList.AddError(v2Err)
			}
		}
		if cvss.GetV3() != nil {
			baseScore, cvssV3, v3Err := toCVSSV3Scores(cvss, vuln.GetCve())
			if v3Err == nil && cvssV3 != nil {
				// overwrite if v3 available
				score.CvssScore = &storage.CVSSScore_Cvssv3{Cvssv3: cvssV3}
				// CVSS metrics has maximum two entries, one from NVD, one from Rox updater if available
				if len(CVSSMetrics) == 1 || (len(CVSSMetrics) > 1 && cvss.GetSource() != v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD) {
					vuln.CvssV3 = cvssV3.CloneVT()
					// overwrite if v3 available
					vuln.ScoreVersion = storage.EmbeddedVulnerability_V3
					vuln.Cvss = baseScore
					vuln.Link = cvss.GetUrl()
				}
			} else {
				errList.AddError(v3Err)
			}
		}
		if score.CvssScore != nil {
			scores = append(scores, score)
		}
	}

	if len(scores) > 0 {
		vuln.CvssMetrics = scores
		if errList.Empty() {
			return nil
		}
	}

	return errList.ToError()
}

func CVSSSource(source v4.VulnerabilityReport_Vulnerability_CVSS_Source) storage.Source {
	switch source {
	case v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_NVD:
		return storage.Source_SOURCE_NVD
	case v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_OSV:
		return storage.Source_SOURCE_OSV
	case v4.VulnerabilityReport_Vulnerability_CVSS_SOURCE_RED_HAT:
		return storage.Source_SOURCE_RED_HAT
	default:
		return storage.Source_SOURCE_UNKNOWN
	}
}

func toCVSSV2Scores(vulnCVSS *v4.VulnerabilityReport_Vulnerability_CVSS, cve string) (float32, *storage.CVSSV2, error) {
	v2 := vulnCVSS.GetV2()
	c, err := cvssv2.ParseCVSSV2(v2.GetVector())
	if err == nil {
		err = cvssv2.CalculateScores(c)
		if err != nil {
			return 0, nil, fmt.Errorf("calculating CVSS v2 scores: %w", err)
		}
		// Use the report's score if it exists.
		if baseScore := v2.GetBaseScore(); baseScore != 0.0 && baseScore != c.GetScore() {
			log.Debugf("Calculated CVSSv2 score does not match given base score (%f != %f) for %s. Using given score...", c.GetScore(), baseScore, cve)
			c.Score = baseScore
		}
		c.Severity = cvssv2.Severity(c.GetScore())
		return c.GetScore(), c, nil
	}
	return 0, nil, fmt.Errorf("parsing CVSS v2 vector: %w", err)
}

func toCVSSV3Scores(vulnCVSS *v4.VulnerabilityReport_Vulnerability_CVSS, cve string) (float32, *storage.CVSSV3, error) {
	v3 := vulnCVSS.GetV3()
	c, err := cvssv3.ParseCVSSV3(v3.GetVector())
	if err == nil {
		if err := cvssv3.CalculateScores(c); err != nil {
			return 0, nil, fmt.Errorf("calculating CVSS v3 scores: %w", err)
		}
		// Use the report's score if it exists and differs from the calculated score
		if baseScore := v3.GetBaseScore(); baseScore != 0.0 && baseScore != c.GetScore() {
			log.Debugf("Calculated CVSSv3 score does not match given base score (calculated: %f, given: %f) for %s. Using given score...", c.GetScore(), baseScore, cve)
			c.Score = baseScore
		}
		c.Severity = cvssv3.Severity(c.GetScore())
		return c.GetScore(), c, nil
	}
	return 0, nil, fmt.Errorf("parsing CVSS v3 vector: %w", err)
}

// link returns the first link from space separated list of links (which is how ClairCore provides links).
// The ACS UI will fail to show a vulnerability's link if it is an invalid URL.
func link(links string) string {
	link, _, _ := strings.Cut(links, " ")
	return link
}

// maybeOverwriteSeverity overwrites vuln.Severity with one derived from the CVSS scores
// if vuln.Severity == storage.VulnerabilitySeverity_UNKNOWN_VULNERABILITY_SEVERITY.
func maybeOverwriteSeverity(vuln *storage.EmbeddedVulnerability) {
	vuln.Severity = cvss.VulnToSeverity(cvss.NewFromEmbeddedVulnerability(vuln))
}

func normalizedSeverity(severity v4.VulnerabilityReport_Vulnerability_Severity) storage.VulnerabilitySeverity {
	switch severity {
	case v4.VulnerabilityReport_Vulnerability_SEVERITY_LOW:
		return storage.VulnerabilitySeverity_LOW_VULNERABILITY_SEVERITY
	case v4.VulnerabilityReport_Vulnerability_SEVERITY_MODERATE:
		return storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY
	case v4.VulnerabilityReport_Vulnerability_SEVERITY_IMPORTANT:
		return storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY
	case v4.VulnerabilityReport_Vulnerability_SEVERITY_CRITICAL:
		return storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY
	default:
		return storage.VulnerabilitySeverity_UNKNOWN_VULNERABILITY_SEVERITY
	}
}

// os retrieves the OS name:version for the image represented by the given
// vulnerability report.
// If there are zero known distributions for the image or if there are multiple distributions,
// return "unknown", as StackRox only supports a single base-OS at this time.
func os(report *v4.VulnerabilityReport) string {
	dists := distributions(report)
	if len(dists) != 1 {
		return "unknown"
	}

	var dist *v4.Distribution
	for _, d := range dists {
		dist = d
		break
	}
	return dist.GetDid() + ":" + dist.GetVersionId()
}

func distributions(report *v4.VulnerabilityReport) map[string]*v4.Distribution {
	dists := report.GetContents().GetDistributions()
	if len(dists) == 0 {
		// Fallback to the deprecated slice, if needed.
		dists = make(map[string]*v4.Distribution, len(report.GetContents().GetDistributionsDEPRECATED()))
		for _, dist := range report.GetContents().GetDistributionsDEPRECATED() {
			dists[dist.GetId()] = dist
		}
	}

	return dists
}

func aliasKey(alias *v4.VulnerabilityReport_Alias) string {
	return alias.GetSpace() + ":" + alias.GetName()
}

func getPackageLayerSHA(report *v4.VulnerabilityReport, pkgID string) (string, bool) {
	env := environment(report, pkgID)
	if env == nil {
		return "", false
	}
	return env.GetIntroducedIn(), true
}

func getPackageLayerIndex(report *v4.VulnerabilityReport, layerSHAToIndex map[string]int32, pkgID string) (int32, bool) {
	layerSHA, ok := getPackageLayerSHA(report, pkgID)
	if !ok {
		return 0, false
	}
	layerIdx, ok := layerSHAToIndex[layerSHA]
	return layerIdx, ok
}

// redHatMaxLayerIndex returns the highest layer index among RHCC-marked ancestry packages.
func redHatMaxLayerIndex(report *v4.VulnerabilityReport, layerSHAToIndex map[string]int32) (int32, bool) {
	contents := report.GetContents()
	if len(layerSHAToIndex) == 0 || contents == nil {
		return 0, false
	}

	maxLayerIdx := int32(-1)
	for pkgID, pkg := range packagesByID(contents) {
		if pkg == nil || pkg.GetKind() != "ancestry" || !packageHasRepositoryKey(report, pkgID, rhcc.RepositoryKey) {
			continue
		}
		layerIdx, ok := getPackageLayerIndex(report, layerSHAToIndex, pkgID)
		if !ok {
			continue
		}
		if layerIdx > maxLayerIdx {
			maxLayerIdx = layerIdx
		}
	}
	if maxLayerIdx < 0 {
		return 0, false
	}
	return maxLayerIdx, true
}

// filterRedHatLayerVulnerabilities removes non-Red Hat VEX findings at or below the
// highest RHCC-marked ancestry layer. Findings above it are unchanged.
func filterRedHatLayerVulnerabilities(report *v4.VulnerabilityReport, layerSHAToIndex map[string]int32) {
	maxLayerIdx, ok := redHatMaxLayerIndex(report, layerSHAToIndex)
	if !ok {
		return
	}

	for pkgID, vulnIDs := range report.GetPackageVulnerabilities() {
		pkgLayerIdx, ok := getPackageLayerIndex(report, layerSHAToIndex, pkgID)
		if !ok || pkgLayerIdx > maxLayerIdx {
			continue
		}
		filtered := make([]string, 0, len(vulnIDs.GetValues()))
		for _, vulnID := range vulnIDs.GetValues() {
			if report.GetVulnerabilities()[vulnID].GetUpdater() == redHatVEXUpdaterName {
				filtered = append(filtered, vulnID)
			}
		}
		if len(filtered) == 0 {
			delete(report.PackageVulnerabilities, pkgID) //nolint:protogetter // mutation requires direct field access
		} else {
			report.PackageVulnerabilities[pkgID] = &v4.StringList{Values: filtered}
		}
	}
}

// filterNotAffectedVulnerabilities removes vulnerabilities from PackageVulnerabilities
// when they are covered by VEX not-affected assertions via AncestryPackage entries.
// A package is covered if it was introduced at or below the AncestryPackage's layer
// and shares a common alias with the not-affected vulnerability.
func filterNotAffectedVulnerabilities(report *v4.VulnerabilityReport, layerSHAToIndex map[string]int32) {
	if len(report.GetPackageNotVulnerable()) == 0 {
		return
	}

	// Find AncestryPackage entries. A package introduced at or before that
	// layer is also not affected, so keep the highest layer index per alias.
	aliasKeyToLayerIndex := make(map[string]int32)
	for pkgID, vulnIDs := range report.GetPackageNotVulnerable() {
		pkg := report.GetContents().GetPackages()[pkgID]
		if pkg == nil || pkg.GetKind() != "ancestry" {
			continue
		}

		layerIdx, ok := getPackageLayerIndex(report, layerSHAToIndex, pkgID)
		if !ok {
			continue
		}

		for _, vulnID := range vulnIDs.GetValues() {
			vuln := report.GetVulnerabilities()[vulnID]
			if vuln == nil {
				continue
			}
			for _, alias := range vuln.GetAliases() {
				key := aliasKey(alias)
				if cur, ok := aliasKeyToLayerIndex[key]; !ok || layerIdx > cur {
					aliasKeyToLayerIndex[key] = layerIdx
				}
			}
		}
	}

	if len(aliasKeyToLayerIndex) == 0 {
		return
	}

	// Remove PackageVulnerabilities entries covered by a same-or-lower-layer
	// not-affected assertion.
	for pkgID, vulnIDs := range report.GetPackageVulnerabilities() {
		pkgLayerIdx, ok := getPackageLayerIndex(report, layerSHAToIndex, pkgID)
		if !ok {
			continue
		}

		var filtered []string
		for _, vulnID := range vulnIDs.GetValues() {
			vuln := report.GetVulnerabilities()[vulnID]
			if vuln == nil {
				filtered = append(filtered, vulnID)
				continue
			}

			removed := false
			for _, alias := range vuln.GetAliases() {
				if layerIdx, ok := aliasKeyToLayerIndex[aliasKey(alias)]; ok && pkgLayerIdx <= layerIdx {
					removed = true
					break
				}
			}

			if removed {
				log.Debugf("Suppressing vuln %q for package %q due to VEX not-affected assertion", vuln.GetName(), pkgID)
			} else {
				filtered = append(filtered, vulnID)
			}
		}

		if len(filtered) == 0 {
			delete(report.PackageVulnerabilities, pkgID) //nolint:protogetter // mutation requires direct field access
		} else {
			report.PackageVulnerabilities[pkgID] = &v4.StringList{Values: filtered}
		}
	}
}

// filterOSVSupersededByRedHatVEX removes osv/*-sourced vulnerabilities from
// PackageVulnerabilities when a rhel-vex updater vulnerability shares a
// CVE alias at or above the OSV package's layer.
func filterOSVSupersededByRedHatVEX(report *v4.VulnerabilityReport, layerSHAToIndex map[string]int32) {
	const osvUpdaterPrefix = "osv/"

	if len(report.GetPackageVulnerabilities()) == 0 {
		return
	}

	// Find packages with a rhel-vex vulnerability. An OSV package introduced
	// at or before that layer is superseded too, so keep the highest layer per alias.
	aliasKeyToLayerIndex := make(map[string]int32)
	for pkgID, vulnIDs := range report.GetPackageVulnerabilities() {
		// Only consider OCI (RHCC) packages.
		if !packageHasRepositoryKey(report, pkgID, rhcc.RepositoryKey) {
			continue
		}

		layerIdx, ok := getPackageLayerIndex(report, layerSHAToIndex, pkgID)
		if !ok {
			continue
		}

		for _, vulnID := range vulnIDs.GetValues() {
			vuln := report.GetVulnerabilities()[vulnID]
			if vuln == nil || vuln.GetUpdater() != redHatVEXUpdaterName {
				continue
			}
			for _, alias := range vuln.GetAliases() {
				key := aliasKey(alias)
				if cur, ok := aliasKeyToLayerIndex[key]; !ok || layerIdx > cur {
					aliasKeyToLayerIndex[key] = layerIdx
				}
			}
		}
	}

	if len(aliasKeyToLayerIndex) == 0 {
		return
	}

	// Remove osv/* vulnerabilities covered by a same-or-lower-layer rhel-vex vulnerability.
	for pkgID, vulnIDs := range report.GetPackageVulnerabilities() {
		pkgLayerIdx, ok := getPackageLayerIndex(report, layerSHAToIndex, pkgID)
		if !ok {
			continue
		}

		var filtered []string
		for _, vulnID := range vulnIDs.GetValues() {
			vuln := report.GetVulnerabilities()[vulnID]
			if vuln == nil || !strings.HasPrefix(vuln.GetUpdater(), osvUpdaterPrefix) {
				filtered = append(filtered, vulnID)
				continue
			}

			removed := false
			for _, alias := range vuln.GetAliases() {
				if layerIdx, ok := aliasKeyToLayerIndex[aliasKey(alias)]; ok && pkgLayerIdx <= layerIdx {
					removed = true
					break
				}
			}

			if removed {
				log.Debugf("Suppressing OSV vuln %q for package %q in favor of Red Hat VEX", vuln.GetName(), pkgID)
			} else {
				filtered = append(filtered, vulnID)
			}
		}

		if len(filtered) == 0 {
			delete(report.PackageVulnerabilities, pkgID) //nolint:protogetter // mutation requires direct field access
		} else {
			report.PackageVulnerabilities[pkgID] = &v4.StringList{Values: filtered}
		}
	}
}

// Removes OSV.dev findings for Go packages at or below the
// highest RHCC-marked ancestry layer. Red Hat backports Go fixes, so OSV data keeps
// reporting fixed versions.
func filterRedHatLayerGoOSVVulnerabilities(report *v4.VulnerabilityReport, layerSHAToIndex map[string]int32) {
	maxLayerIdx, ok := redHatMaxLayerIndex(report, layerSHAToIndex)
	if !ok {
		return
	}

	for pkgID, vulnIDs := range report.GetPackageVulnerabilities() {
		sourceType, _ := ParsePackageDB(environment(report, pkgID).GetPackageDb())
		if sourceType != storage.SourceType_GO {
			continue
		}
		pkgLayerIdx, ok := getPackageLayerIndex(report, layerSHAToIndex, pkgID)
		if !ok || pkgLayerIdx > maxLayerIdx {
			continue
		}
		filtered := make([]string, 0, len(vulnIDs.GetValues()))
		for _, vulnID := range vulnIDs.GetValues() {
			vuln := report.GetVulnerabilities()[vulnID]
			if vuln == nil || vuln.GetUpdater() != osvGoUpdaterName {
				filtered = append(filtered, vulnID)
				continue
			}
			log.Debugf("Suppressing OSV vuln %q for Go package %q in Red Hat image layer", vuln.GetName(), pkgID)
		}
		if len(filtered) == 0 {
			delete(report.PackageVulnerabilities, pkgID) //nolint:protogetter // mutation requires direct field access
		} else {
			report.PackageVulnerabilities[pkgID] = &v4.StringList{Values: filtered}
		}
	}
}

func notes(report *v4.VulnerabilityReport) []storage.ImageScan_Note {
	notes := make([]storage.ImageScan_Note, 0, len(v4.VulnerabilityReport_Note_value))

	for _, note := range report.GetNotes() {
		switch note {
		case v4.VulnerabilityReport_NOTE_OS_UNSUPPORTED:
			notes = append(notes, storage.ImageScan_OS_CVES_UNAVAILABLE)
		case v4.VulnerabilityReport_NOTE_OS_UNKNOWN:
			notes = append(notes, storage.ImageScan_OS_UNAVAILABLE)
		default:
			// Ignore unknown/unsupported note.
		}
	}

	// Flag Go components whose version cannot be compared. OSV matching skips
	// these silently. Do not treat a comparable pseudo-version, including
	// v0.0.0-, as unresolvable, and do not treat Red Hat layer OSV suppression
	// as a missing version: those packages still have a version and remain
	// covered by VEX.
	if goComponentVersionUnavailable(report) {
		notes = append(notes, storage.ImageScan_COMPONENT_VERSION_UNAVAILABLE)
	}

	if len(notes) > 0 {
		notes = append(notes, storage.ImageScan_PARTIAL_SCAN_DATA)
	}

	return notes
}

// goComponentVersionUnavailable reports whether CVE matching was skipped for a
// Go component because its version cannot be compared.
func goComponentVersionUnavailable(report *v4.VulnerabilityReport) bool {
	contents := report.GetContents()
	if contents == nil {
		return false
	}
	for id, pkg := range packagesByID(contents) {
		source, _ := ParsePackageDB(environment(report, id).GetPackageDb())
		if source != storage.SourceType_GO {
			continue
		}
		if goVersionUnresolvable(pkg.GetVersion()) {
			return true
		}
	}
	return false
}

// goVersionUnresolvable reports versions that cannot be compared to a CVE
// range. Go records "(devel)" when a main module was built without a version.
func goVersionUnresolvable(version string) bool {
	version = strings.TrimSpace(version)
	return version == "" || strings.HasPrefix(version, "(devel)")
}

// mergeFixFields overwrites fix-related fields on dst when src has more
// recent or more complete fix data. Priority: later fix date, has fix over
// doesn't, matches package-level fix version, higher version by numeric
// comparison.
func mergeFixFields(dst, src *storage.EmbeddedVulnerability, pkgFixedByVersion string) {
	c := cmp.Or(
		protocompat.CompareTimestamps(src.GetFixAvailableTimestamp(), dst.GetFixAvailableTimestamp()),
		compareFixVersions(src.GetFixedBy(), dst.GetFixedBy(), pkgFixedByVersion),
	)
	if c > 0 {
		applyFixFields(dst, src)
	}
}

// compareFixVersions returns positive when a represents a more complete or
// higher fix version than b. Priority: having a fix over not, matching
// pkgFixedBy, higher version by numeric comparison.
func compareFixVersions(a, b, pkgFixedBy string) int {
	aHasFix, bHasFix := a != "", b != ""
	if aHasFix != bHasFix {
		if aHasFix {
			return 1
		}
		return -1
	}
	if !aHasFix {
		return 0
	}
	if pkgFixedBy != "" && (a == pkgFixedBy) != (b == pkgFixedBy) {
		if a == pkgFixedBy {
			return 1
		}
		return -1
	}
	// Reaching here means both have a fix, neither matches pkgFixedBy (or it
	// is empty), and the versions disagree. This is rare — it requires two
	// sources to report different fix versions for the same CVE. Use a
	// deterministic numeric comparison so the result is stable across runs.
	if a != b {
		c := compareNumericSegments(a, b)
		winner := a
		if c < 0 {
			winner = b
		}
		log.Debugf("fix version mismatch during dedup: %q vs %q, picking %q via numeric comparison", a, b, winner)
		return c
	}
	return 0
}

// applyFixFields overwrites fix-related fields on dst from src.
func applyFixFields(dst, src *storage.EmbeddedVulnerability) {
	dst.Advisory = src.GetAdvisory()
	dst.Datasource = src.GetDatasource()
	dst.FixAvailableTimestamp = src.GetFixAvailableTimestamp()
	dst.SetFixedBy = src.GetSetFixedBy()
}

// compareNumericSegments compares two strings by extracting their numeric
// segments and comparing left-to-right, falling back to lexicographic order.
func compareNumericSegments(a, b string) int {
	if c := slices.Compare(splitVersionNumbers(a), splitVersionNumbers(b)); c != 0 {
		return c
	}
	return cmp.Compare(a, b)
}

func splitVersionNumbers(v string) []int {
	matches := digitSegment.FindAllString(v, -1)
	nums := make([]int, 0, len(matches))
	for _, m := range matches {
		n, _ := strconv.Atoi(m)
		nums = append(nums, n)
	}
	return nums
}

// mergeScoringFields overwrites scoring-related fields on dst when src has more
// complete or higher-severity scoring data. Priority: more CVSS metrics, higher
// severity, higher CVSS base score.
//
// Origin is set here defensively so that if in the future multiple updaters
// report the same CVE, Origin reflects the source that won the scoring
// comparison, keeping the assignment deterministic rather than dependent
// on input order.
func mergeScoringFields(dst, src *storage.EmbeddedVulnerability) {
	c := cmp.Or(
		cmp.Compare(len(src.GetCvssMetrics()), len(dst.GetCvssMetrics())),
		cmp.Compare(src.GetSeverity(), dst.GetSeverity()),
		cmp.Compare(src.GetCvss(), dst.GetCvss()),
	)
	if c <= 0 {
		return
	}

	dst.Summary = src.GetSummary()
	dst.Severity = src.GetSeverity()
	dst.CvssV2 = src.GetCvssV2()
	dst.CvssV3 = src.GetCvssV3()
	dst.Cvss = src.GetCvss()
	dst.ScoreVersion = src.GetScoreVersion()
	dst.CvssMetrics = src.GetCvssMetrics()
	dst.NvdCvss = src.GetNvdCvss()
	dst.Link = src.GetLink()
	dst.PublishedOn = src.GetPublishedOn()
	dst.Epss = src.GetEpss()
	dst.Exploit = src.GetExploit()
	dst.CisaKev = src.GetExploit() != nil
	dst.Origin = src.GetOrigin()
}

var updaterOrigins = []struct {
	prefix string
	origin storage.VulnOrigin
}{
	{"alpine-", storage.VulnOrigin_VULN_ORIGIN_ALPINE},
	{"aws-", storage.VulnOrigin_VULN_ORIGIN_AMAZON},
	{"debian/", storage.VulnOrigin_VULN_ORIGIN_DEBIAN},
	{"oracle-", storage.VulnOrigin_VULN_ORIGIN_ORACLE},
	{"osv/", storage.VulnOrigin_VULN_ORIGIN_OSV},
	{"photon-", storage.VulnOrigin_VULN_ORIGIN_PHOTON},
	{"rhel-", storage.VulnOrigin_VULN_ORIGIN_RED_HAT},
	{"suse-", storage.VulnOrigin_VULN_ORIGIN_SUSE},
	{"ubuntu/", storage.VulnOrigin_VULN_ORIGIN_UBUNTU},
}

// vulnOrigin translates a Claircore updater name into VulnOrigin.
//
// ASSUMPTION: updater names follow prefix conventions observed in Claircore.
// These names are exposed via the API but their values are not guaranteed
// to be stable.
//
// TODO(ROX-36340): Replace this prefix-based translation with something
// more stable.
func vulnOrigin(updater string) storage.VulnOrigin {
	for _, e := range updaterOrigins {
		if strings.HasPrefix(updater, e.prefix) {
			return e.origin
		}
	}
	return storage.VulnOrigin_VULN_ORIGIN_OTHER
}
