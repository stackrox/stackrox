package inmem

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/quay/claircore"
	"github.com/quay/claircore/datastore"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/quay/claircore/toolkit/types"
)

// noMatch is the sentinel dict-id meaning "the record's value is not present in
// the fragment's dictionary", so no row can possibly match on that field.
const (
	noMatch  int32 = -1
	noMatch8 int8  = -1
)

// nameKindKey indexes contiguous row spans by (package name, package kind).
type nameKindKey struct {
	name string
	kind uint8
}

// nameSpan identifies a contiguous range of row indices in matchRows/rowDetails.
type nameSpan struct {
	start int32
	count int32
}

// snapshot is an immutable, (pkgName, kind)-sorted fragment for a single
// updater. Packed hot/cold row arrays and advisory metadata live in an off-heap
// read-only mmap .col file, and cold display strings live in an off-heap
// 16 KiB block-compressed .blob file; string dictionaries and byNameKind stay
// on the Go heap so returned Vulnerability values hold no pointers into mmap
// regions.
type snapshot struct {
	refs atomic.Int64
	id   uint32 // immutable, monotonic fragment ID assigned by Store

	// Dictionaries (dedup, Go heap). Packed structs below index into these.
	cveNames   []string
	pkgVers    []string
	modules    []string
	arches     []string
	fixedVers  []string
	verKinds   []string
	updaters   []string
	severities []string
	repos      []claircore.Repository
	dists      []claircore.Distribution
	aliasDict  []claircore.Alias

	// Known distributions contributed by this fragment (mirrors
	// scanner/datastore/postgres/distributions.go, including RHEL/Hummingbird CPEs).
	knownDists []claircore.Distribution

	// Packed off-heap sections (mmap-backed in cols after finish()).
	matchRows     []matchRow
	rowDetails    []rowDetail
	advisories    []advisoryRec
	ranges        []verRange
	aliasPostings []int32

	// Contiguous (pkgName, kind) -> [start : start+count) index.
	byNameKind map[nameKindKey]nameSpan

	// Small query-time lookup dicts.
	moduleIdx   map[string]int32
	verKindIdx  map[string]int8
	hasFixedAny bool

	display *displayStore
	cols    *colsStore

	nrows int
}

func (s *snapshot) retain() {
	if s != nil {
		s.refs.Add(1)
	}
}

func (s *snapshot) release() {
	if s != nil && s.refs.Add(-1) == 0 {
		if s.display != nil {
			s.display.release()
		}
		if s.cols != nil {
			s.cols.release()
		}
	}
}

func (s *snapshot) spanFor(name string, kind types.PackageKind) (nameSpan, bool) {
	if name == "" {
		return nameSpan{}, false
	}
	sp, ok := s.byNameKind[nameKindKey{name: name, kind: uint8(kind)}]
	return sp, ok && sp.count > 0
}

// reconstruct rebuilds a *claircore.Vulnerability for a single row, excluding
// the cold display fields (description/links/severity), which are filled only
// for rows that survive opts.Vulnerable.
func (s *snapshot) reconstruct(row int32, id, pkgName string, pkgKind types.PackageKind) *claircore.Vulnerability {
	mr := &s.matchRows[row]
	rd := &s.rowDetails[row]
	adv := &s.advisories[rd.advisoryID]
	repo := s.repos[mr.repoID]

	v := &claircore.Vulnerability{
		ID:                 id,
		Updater:            s.updaters[adv.updaterID],
		Name:               s.cveNames[adv.cveID],
		NormalizedSeverity: claircore.Severity(adv.normSev),
		FixedInVersion:     s.fixedVers[rd.fixedID],
		ArchOperation:      claircore.ArchOp(rd.archop),
		Invert:             mr.flags&flagInvert != 0,
		Issued:             time.Unix(adv.issued, 0).UTC(),
		Package: &claircore.Package{
			Name:    pkgName,
			Version: s.pkgVers[rd.pkgVerID],
			Kind:    pkgKind,
			Module:  s.modules[mr.moduleID],
			Arch:    s.arches[rd.archID],
		},
		Repo: &claircore.Repository{
			Name: repo.Name,
			Key:  repo.Key,
			URI:  repo.URI,
		},
	}
	if d := mr.distID; d >= 0 {
		dd := s.dists[d]
		v.Dist = &dd
	} else {
		v.Dist = &claircore.Distribution{}
	}
	if ri := mr.rangeIdx; ri >= 0 {
		k := s.verKinds[mr.verKindID]
		vr := &s.ranges[ri]
		v.Range = &claircore.Range{}
		v.Range.Lower.Kind, v.Range.Lower.V = k, vr.lower
		v.Range.Upper.Kind, v.Range.Upper.V = k, vr.upper
	}
	if adv.aliasCount > 0 {
		v.Aliases = make([]claircore.Alias, 0, adv.aliasCount)
		for _, p := range s.aliasPostings[adv.aliasStart : adv.aliasStart+adv.aliasCount] {
			v.Aliases = append(v.Aliases, s.aliasDict[p])
		}
	}
	if adv.selfID >= 0 {
		v.Self = s.aliasDict[adv.selfID]
	}
	return v
}

func (s *snapshot) fillDisplay(v *claircore.Vulnerability, row int32) error {
	adv := &s.advisories[s.rowDetails[row].advisoryID]
	if si := adv.sevI; si >= 0 && int(si) < len(s.severities) {
		v.Severity = s.severities[si]
	}
	if s.display == nil {
		return nil
	}
	var err error
	if v.Description, err = s.display.description(adv.descI); err != nil {
		return err
	}
	if v.Links, err = s.display.links(adv.linkI); err != nil {
		return err
	}
	return nil
}

// recFilter precomputes, once per distinct (dist, repo, module, verKind) tuple
// in a fragment, acceptable dictionary IDs and boolean masks so the per-row
// test is pure integer/boolean comparison.
type recFilter struct {
	impossible bool

	hasModule, hasFixed bool
	module              int32

	repoConstrained bool
	okRepo          []bool

	distConstrained bool
	okDist          []bool
	okEmptyDist     bool

	versionFilter bool
	recV          [10]int32
	verKindID     int8
}

// canMatch reports whether this fragment can possibly satisfy opts for any
// record, enabling O(1) fragment-level pruning in Store.Get.
func (s *snapshot) canMatch(opts datastore.GetOpts) bool {
	if s.nrows == 0 {
		return false
	}
	if opts.VersionFiltering && len(s.ranges) == 0 {
		return false
	}
	for _, m := range opts.Matchers {
		if m == driver.HasFixedInVersion && !s.hasFixedAny {
			return false
		}
	}
	return true
}

func (s *snapshot) buildFilter(rec *claircore.IndexRecord, opts datastore.GetOpts) (recFilter, error) {
	f := recFilter{module: noMatch, verKindID: noMatch8}
	var (
		hasRepoName, hasRepoKey bool
		distMs                  []driver.MatchConstraint
	)
	for _, m := range opts.Matchers {
		switch m {
		case driver.PackageModule:
			f.hasModule = true
			if rec.Package != nil {
				if id, ok := s.moduleIdx[rec.Package.Module]; ok {
					f.module = id
				}
			}
			if f.module == noMatch {
				f.impossible = true
			}
		case driver.RepositoryName:
			hasRepoName = true
		case driver.RepositoryKey:
			hasRepoKey = true
		case driver.HasFixedInVersion:
			f.hasFixed = true
			if !s.hasFixedAny {
				f.impossible = true
			}
		case driver.DistributionDID, driver.DistributionName, driver.DistributionVersionID,
			driver.DistributionVersion, driver.DistributionVersionCodeName,
			driver.DistributionPrettyName, driver.DistributionCPE, driver.DistributionArch:
			distMs = append(distMs, m)
		default:
			return recFilter{}, fmt.Errorf("inmem: unknown match constraint: %v", m)
		}
	}
	if hasRepoName || hasRepoKey {
		f.repoConstrained = true
		if rec.Repository == nil {
			f.impossible = true
		} else {
			f.okRepo = make([]bool, len(s.repos))
			anyRepo := false
			for i := range s.repos {
				if hasRepoName && s.repos[i].Name != rec.Repository.Name {
					continue
				}
				if hasRepoKey && s.repos[i].Key != rec.Repository.Key {
					continue
				}
				f.okRepo[i] = true
				anyRepo = true
			}
			if !anyRepo {
				f.impossible = true
			}
		}
	}
	if len(distMs) > 0 {
		f.distConstrained = true
		f.okDist = make([]bool, len(s.dists))
		anyOk := false
		for i := range s.dists {
			if distMatches(s.dists[i], rec.Distribution, distMs) {
				f.okDist[i] = true
				anyOk = true
			}
		}
		f.okEmptyDist = distMatches(claircore.Distribution{}, rec.Distribution, distMs)
		if !anyOk && !f.okEmptyDist {
			f.impossible = true
		}
	}
	if opts.VersionFiltering && rec.Package != nil {
		f.versionFilter = true
		f.recV = rec.Package.NormalizedVersion.V
		if id, ok := s.verKindIdx[rec.Package.NormalizedVersion.Kind]; ok {
			f.verKindID = id
		} else {
			f.impossible = true
		}
	}
	return f, nil
}

func distMatches(vd claircore.Distribution, rd *claircore.Distribution, ms []driver.MatchConstraint) bool {
	if rd == nil {
		return false
	}
	for _, m := range ms {
		switch m {
		case driver.DistributionDID:
			if vd.DID != rd.DID {
				return false
			}
		case driver.DistributionName:
			if vd.Name != rd.Name {
				return false
			}
		case driver.DistributionVersionID:
			if vd.VersionID != rd.VersionID {
				return false
			}
		case driver.DistributionVersion:
			if vd.Version != rd.Version {
				return false
			}
		case driver.DistributionVersionCodeName:
			if vd.VersionCodeName != rd.VersionCodeName {
				return false
			}
		case driver.DistributionPrettyName:
			if vd.PrettyName != rd.PrettyName {
				return false
			}
		case driver.DistributionArch:
			if vd.Arch != rd.Arch {
				return false
			}
		case driver.DistributionCPE:
			if vd.CPE.String() != rd.CPE.String() {
				return false
			}
		}
	}
	return true
}

// rowPasses is the per-row, allocation-free predicate replicating Postgres
// querybuilder.go's WHERE clause against a single 16-byte matchRow.
func (s *snapshot) rowPasses(mr *matchRow, f *recFilter) bool {
	if f.hasModule && mr.moduleID != f.module {
		return false
	}
	if f.repoConstrained && !f.okRepo[mr.repoID] {
		return false
	}
	if f.hasFixed && mr.flags&flagHasFixed == 0 {
		return false
	}
	if f.distConstrained {
		if d := mr.distID; d >= 0 {
			if !f.okDist[d] {
				return false
			}
		} else if !f.okEmptyDist {
			return false
		}
	}
	if f.versionFilter {
		ri := mr.rangeIdx
		if ri < 0 || mr.verKindID != f.verKindID {
			return false
		}
		vr := &s.ranges[ri]
		if !(cmp10(f.recV, vr.lower) >= 0 && cmp10(f.recV, vr.upper) < 0) {
			return false
		}
	}
	return true
}

// matchRecord evaluates all contiguous candidate rows for rec in this fragment,
// invokes opts.Vulnerable (when provided) BEFORE decompressing cold display
// strings, and forwards surviving vulnerabilities to emit.
func (s *snapshot) matchRecord(
	ctx context.Context,
	rec *claircore.IndexRecord,
	f *recFilter,
	opts datastore.GetOpts,
	emit func(*claircore.Vulnerability),
) error {
	if f.impossible {
		return nil
	}

	considerSpan := func(pkgName string, kind types.PackageKind) error {
		sp, ok := s.spanFor(pkgName, kind)
		if !ok {
			return nil
		}
		end := sp.start + sp.count
		for row := sp.start; row < end; row++ {
			if !s.rowPasses(&s.matchRows[row], f) {
				continue
			}
			v := s.reconstruct(row, globalID(s.id, row), pkgName, kind)
			if opts.Vulnerable != nil {
				ok, err := opts.Vulnerable(ctx, rec, v)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			if err := s.fillDisplay(v, row); err != nil {
				return err
			}
			emit(v)
		}
		return nil
	}

	if err := considerSpan(rec.Package.Name, rec.Package.Kind); err != nil {
		return err
	}
	if src := rec.Package.Source; src != nil {
		if src.Name != rec.Package.Name || src.Kind != rec.Package.Kind {
			if err := considerSpan(src.Name, src.Kind); err != nil {
				return err
			}
		}
	}
	return nil
}

// cmp10 compares two [10]int32 vectors lexicographically, matching Postgres
// int[] ordering used by vulnerable_range @>.
func cmp10(a, b [10]int32) int {
	for i := range 10 {
		switch {
		case a[i] < b[i]:
			return -1
		case a[i] > b[i]:
			return 1
		}
	}
	return 0
}
