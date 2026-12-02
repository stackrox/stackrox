package inmem

import (
	"context"
	"fmt"
	"math"
	"slices"
	"unique"

	"github.com/quay/claircore"
	"github.com/quay/claircore/datastore"
)

type distRepoKey struct {
	distID int16
	repoID int32
}

type rowDedupKey struct {
	pkgName string
	kind    uint8
	mr      matchRow
	rd      rowDetail
}

// snapshotBuilder incrementally compiles an immutable, (pkgName, kind)-sorted
// fragment from a vulnerability stream. Display strings are streamed directly
// to the off-heap block blob as rows arrive.
type snapshotBuilder struct {
	s       *snapshot
	dir     string
	maxRows int

	cve    *intern[string]
	pkgVer *intern[string]
	mod    *intern[string]
	arch   *intern[string]
	fx     *intern[string]
	vk     *intern[string]
	upd    *intern[string]
	sev    *intern[string]
	repo   *intern[claircore.Repository]
	alias  *intern[claircore.Alias]
	dist   *intern[claircore.Distribution]
	adv    *intern[advisoryRec]
	rng    *intern[verRange]

	distRepoPairs  map[distRepoKey]struct{}
	seenRows       map[rowDedupKey]struct{}
	byKey          map[nameKindKey][]int32
	display        *displayBuilder
	matchRows      []matchRow
	rowDetails     []rowDetail
	aliasScratch   []int32
	prevAliasStart int32
	prevAliasCount int32

	row int32
}

func newSnapshotBuilder(dir string, fragID uint32, maxRows int, maxOffHeapBytes int64) (*snapshotBuilder, error) {
	disp, err := newDisplayBuilder(dir, maxOffHeapBytes)
	if err != nil {
		return nil, err
	}
	return &snapshotBuilder{
		s:             &snapshot{id: fragID},
		dir:           dir,
		maxRows:       maxRows,
		cve:           newIntern[string](),
		pkgVer:        newIntern[string](),
		mod:           newIntern[string](),
		arch:          newIntern[string](),
		fx:            newIntern[string](),
		vk:            newIntern[string](),
		upd:           newIntern[string](),
		sev:           newIntern[string](),
		repo:          newIntern[claircore.Repository](),
		alias:         newIntern[claircore.Alias](),
		dist:          newIntern[claircore.Distribution](),
		adv:           newIntern[advisoryRec](),
		rng:           newIntern[verRange](),
		distRepoPairs: make(map[distRepoKey]struct{}),
		seenRows:      make(map[rowDedupKey]struct{}),
		byKey:         make(map[nameKindKey][]int32),
		display:       disp,
	}, nil
}

func (b *snapshotBuilder) abort() {
	if b.display != nil {
		b.display.abort()
	}
}

// skip mirrors claircore datastore/postgres skipVulnerability: rows without a
// package name are never stored and therefore never matched.
func skip(v *claircore.Vulnerability) bool {
	return v == nil || v.Package == nil || v.Package.Name == ""
}

func (b *snapshotBuilder) add(v *claircore.Vulnerability) error {
	if skip(v) {
		return nil
	}
	if b.row == math.MaxInt32 {
		return fmt.Errorf("inmem: fragment row count overflow (%d)", math.MaxInt32)
	}
	if b.maxRows > 0 && int(b.row) >= b.maxRows {
		return fmt.Errorf("inmem: fragment exceeds max_rows limit (%d)", b.maxRows)
	}

	s := b.s
	pkg := v.Package

	cveID, _ := b.cve.id(v.Name)
	pkgVerID, _ := b.pkgVer.id(pkg.Version)
	moduleID, _ := b.mod.id(pkg.Module)
	archID, _ := b.arch.id(pkg.Arch)
	// Store v.Updater verbatim to match ClairCore Postgres updatevulnerabilities.go.
	updID, _ := b.upd.id(v.Updater)

	var rv claircore.Repository
	if v.Repo != nil {
		rv = claircore.Repository{
			Name: unique.Make(v.Repo.Name).Value(),
			Key:  unique.Make(v.Repo.Key).Value(),
			URI:  unique.Make(v.Repo.URI).Value(),
		}
	}
	repoID, _ := b.repo.id(rv)
	fixedID, _ := b.fx.id(v.FixedInVersion)

	did, err := b.distID(v.Dist)
	if err != nil {
		return err
	}
	b.distRepoPairs[distRepoKey{distID: did, repoID: repoID}] = struct{}{}

	// Version range (sparse). A range is usable only when both bounds share a
	// non-empty kind, matching datastore/postgres rangekind.
	verKind := ""
	hasRange := v.Range != nil && v.Range.Lower.Kind != "" && v.Range.Lower.Kind == v.Range.Upper.Kind
	if hasRange {
		verKind = v.Range.Lower.Kind
	}
	vkID, _ := b.vk.id(verKind)
	if vkID > math.MaxInt8 {
		return fmt.Errorf("inmem: verKind dictionary overflow (%d > %d)", vkID, math.MaxInt8)
	}

	// Cold display off-heap (description & links); severity is a tiny heap dict.
	di, li, err := b.display.write(v.Description, v.Links)
	if err != nil {
		return err
	}
	si, _ := b.sev.id(v.Severity)

	// Match Postgres updatevulnerabilities.go: skip invalid aliases.
	b.aliasScratch = b.aliasScratch[:0]
	for _, a := range v.Aliases {
		if !a.Valid() {
			continue
		}
		aid, err := b.aliasID(a)
		if err != nil {
			return err
		}
		b.aliasScratch = append(b.aliasScratch, aid)
	}
	var aliasStart, aliasCount int32
	if len(b.aliasScratch) > 0 {
		aliasCount = int32(len(b.aliasScratch))
		if b.prevAliasCount == aliasCount &&
			slices.Equal(s.aliasPostings[b.prevAliasStart:b.prevAliasStart+b.prevAliasCount], b.aliasScratch) {
			aliasStart = b.prevAliasStart
		} else {
			if len(s.aliasPostings)+len(b.aliasScratch) > math.MaxInt32 {
				return fmt.Errorf("inmem: alias postings overflow (%d)", math.MaxInt32)
			}
			aliasStart = int32(len(s.aliasPostings))
			s.aliasPostings = append(s.aliasPostings, b.aliasScratch...)
			b.prevAliasStart = aliasStart
			b.prevAliasCount = aliasCount
		}
	}

	selfID := noMatch
	if v.Self.Valid() {
		sid, err := b.aliasID(v.Self)
		if err != nil {
			return err
		}
		selfID = sid
	}

	advID, _ := b.adv.id(advisoryRec{
		issued:     v.Issued.Unix(),
		cveID:      cveID,
		updaterID:  updID,
		descI:      di,
		linkI:      li,
		sevI:       si,
		selfID:     selfID,
		aliasStart: aliasStart,
		aliasCount: aliasCount,
		normSev:    uint8(v.NormalizedSeverity),
	})

	rangeIdx := noMatch
	if hasRange {
		rangeIdx, _ = b.rng.id(verRange{
			lower: v.Range.Lower.V,
			upper: v.Range.Upper.V,
		})
	}

	var flags uint8
	if v.FixedInVersion != "" {
		flags |= flagHasFixed
	}
	if v.Invert {
		flags |= flagInvert
	}

	mr := matchRow{
		moduleID:  moduleID,
		repoID:    repoID,
		rangeIdx:  rangeIdx,
		distID:    did,
		verKindID: int8(vkID),
		flags:     flags,
	}
	rd := rowDetail{
		advisoryID: advID,
		pkgVerID:   pkgVerID,
		archID:     archID,
		fixedID:    fixedID,
		archop:     uint8(v.ArchOperation),
	}
	nk := nameKindKey{
		name: unique.Make(pkg.Name).Value(),
		kind: uint8(pkg.Kind),
	}
	rk := rowDedupKey{pkgName: nk.name, kind: nk.kind, mr: mr, rd: rd}
	if _, dup := b.seenRows[rk]; dup {
		return nil
	}
	b.seenRows[rk] = struct{}{}

	b.matchRows = append(b.matchRows, mr)
	b.rowDetails = append(b.rowDetails, rd)
	b.byKey[nk] = append(b.byKey[nk], b.row)
	b.row++
	return nil
}

func (b *snapshotBuilder) aliasID(a claircore.Alias) (int32, error) {
	if id, ok := b.alias.lookup(a); ok {
		return id, nil
	}
	if len(b.alias.list) >= math.MaxInt32 {
		return 0, fmt.Errorf("inmem: alias dictionary overflow (%d)", math.MaxInt32)
	}
	id, _ := b.alias.id(a)
	return id, nil
}

func (b *snapshotBuilder) distID(d *claircore.Distribution) (int16, error) {
	if d == nil || (d.DID == "" && d.Name == "" && d.VersionID == "" && d.Version == "" && d.VersionCodeName == "" && d.PrettyName == "" && d.Arch == "" && d.CPE.String() == "") {
		return -1, nil
	}
	dd := *d
	dd.ID = ""
	if id, ok := b.dist.lookup(dd); ok {
		return int16(id), nil
	}
	if len(b.dist.list) > math.MaxInt16 {
		return 0, fmt.Errorf("inmem: distribution dictionary overflow (%d > %d)", len(b.dist.list), math.MaxInt16)
	}
	id, _ := b.dist.id(dd)
	return int16(id), nil
}

func (b *snapshotBuilder) finish() (*snapshot, error) {
	s := b.s
	s.nrows = int(b.row)

	display, err := b.display.finish()
	if err != nil {
		return nil, err
	}
	b.display = nil
	s.display = display

	s.cveNames = b.cve.list
	s.pkgVers = b.pkgVer.list
	s.modules = b.mod.list
	s.arches = b.arch.list
	s.fixedVers = b.fx.list
	s.verKinds = b.vk.list
	s.updaters = b.upd.list
	s.severities = b.sev.list
	s.repos = b.repo.list
	s.dists = b.dist.list
	s.aliasDict = b.alias.list
	s.advisories = b.adv.list
	s.ranges = b.rng.list
	// Group rows contiguously by (pkgName, kind) so candidate scans read
	// sequential matchRow entries directly without a postings indirection table.
	s.matchRows = make([]matchRow, 0, s.nrows)
	s.rowDetails = make([]rowDetail, 0, s.nrows)
	s.byNameKind = make(map[nameKindKey]nameSpan, len(b.byKey))
	for nk, rows := range b.byKey {
		start := int32(len(s.matchRows))
		for _, r := range rows {
			s.matchRows = append(s.matchRows, b.matchRows[r])
			s.rowDetails = append(s.rowDetails, b.rowDetails[r])
		}
		s.byNameKind[nk] = nameSpan{start: start, count: int32(len(rows))}
	}
	b.byKey = nil
	b.matchRows = nil
	b.rowDetails = nil

	cols, err := writeColsFile(b.dir, s)
	if err != nil {
		display.release()
		return nil, err
	}
	bindCols(s, cols)

	knownSet := make(map[claircore.Distribution]struct{})
	for pair := range b.distRepoPairs {
		var d *claircore.Distribution
		if pair.distID >= 0 {
			d = &s.dists[pair.distID]
		}
		if kd, ok := extractKnownDist(d, s.repos[pair.repoID].Name); ok {
			knownSet[kd] = struct{}{}
		}
	}
	s.knownDists = make([]claircore.Distribution, 0, len(knownSet))
	for d := range knownSet {
		s.knownDists = append(s.knownDists, d)
	}

	s.moduleIdx = b.mod.m
	s.verKindIdx = make(map[string]int8, len(b.vk.list))
	for i, k := range b.vk.list {
		s.verKindIdx[k] = int8(i)
	}
	s.hasFixedAny = len(b.fx.list) > 1 || (len(b.fx.list) == 1 && b.fx.list[0] != "")

	s.refs.Store(1)
	return s, nil
}

func bindCols(s *snapshot, cols *colsStore) {
	s.cols = cols
	s.matchRows = cols.matchRows
	s.rowDetails = cols.rowDetails
	s.advisories = cols.advisories
	s.ranges = cols.ranges
	s.aliasPostings = cols.aliasPostings
}

func buildFragment(ctx context.Context, dir, updater string, fragID uint32, maxRows int, maxOffHeapBytes int64, it datastore.VulnerabilityIter) (*snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := newSnapshotBuilder(dir, fragID, maxRows, maxOffHeapBytes)
	if err != nil {
		return nil, err
	}
	var iterErr error
	it(func(v *claircore.Vulnerability, err error) bool {
		if ctxErr := ctx.Err(); ctxErr != nil {
			iterErr = ctxErr
			return false
		}
		if err != nil {
			iterErr = err
			return false
		}
		if err := b.add(v); err != nil {
			iterErr = err
			return false
		}
		return true
	})
	if iterErr != nil {
		b.abort()
		return nil, fmt.Errorf("inmem: iterating vulnerabilities for %s: %w", updater, iterErr)
	}
	if err := ctx.Err(); err != nil {
		b.abort()
		return nil, err
	}
	snap, err := b.finish()
	if err != nil {
		b.abort()
		return nil, err
	}
	return snap, nil
}
