package inmem

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"unique"

	"github.com/google/uuid"
	"github.com/quay/claircore"
	"github.com/quay/claircore/datastore"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/quay/claircore/toolkit/types"
	"github.com/quay/claircore/toolkit/types/cpe"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeVuln(name, pkg string, kind types.PackageKind, mutate func(*claircore.Vulnerability)) *claircore.Vulnerability {
	v := &claircore.Vulnerability{
		Name:               name,
		Description:        "desc-" + name,
		Links:              "https://example.invalid/" + name,
		Severity:           "CVSS:3.1/AV:N/AC:L",
		NormalizedSeverity: claircore.High,
		Issued:             time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
		Package: &claircore.Package{
			Name: pkg,
			Kind: kind,
		},
	}
	if mutate != nil {
		mutate(v)
	}
	return v
}

func makeRec(pkgID, pkgName string, kind types.PackageKind, mutate func(*claircore.IndexRecord)) *claircore.IndexRecord {
	r := &claircore.IndexRecord{
		Package: &claircore.Package{
			ID:   pkgID,
			Name: pkgName,
			Kind: kind,
		},
	}
	if mutate != nil {
		mutate(r)
	}
	return r
}

func newTestStore(t *testing.T, byUpdater map[string][]*claircore.Vulnerability) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := NewMatcherStore(Options{BlobDir: dir})
	require.NoError(t, err)
	t.Cleanup(s.Close)

	ctx := context.Background()
	for upd, vs := range byUpdater {
		_, err := s.UpdateVulnerabilities(ctx, upd, driver.Fingerprint("fp-"+upd), vs)
		require.NoError(t, err)
	}
	return s, dir
}

func vulnNames(vulns []*claircore.Vulnerability) []string {
	out := make([]string, 0, len(vulns))
	for _, v := range vulns {
		out = append(out, v.Name)
	}
	return out
}

func TestGetNameAndSourceAndKind(t *testing.T) {
	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"deb": {
			makeVuln("CVE-BIN", "libfoo", types.BinaryPackage, nil),
			makeVuln("CVE-SRC", "foo-src", types.SourcePackage, nil),
			makeVuln("CVE-WRONG-KIND", "libfoo", types.SourcePackage, nil),
		},
	})

	rec := makeRec("pkg-1", "libfoo", types.BinaryPackage, func(r *claircore.IndexRecord) {
		r.Package.Source = &claircore.Package{Name: "foo-src", Kind: types.SourcePackage}
	})
	got, err := s.Get(context.Background(), []*claircore.IndexRecord{rec}, datastore.GetOpts{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"CVE-BIN", "CVE-SRC"}, vulnNames(got["pkg-1"]))
	for _, v := range got["pkg-1"] {
		assert.Equal(t, "desc-"+v.Name, v.Description)
		assert.Equal(t, "https://example.invalid/"+v.Name, v.Links)
		assert.Equal(t, "CVSS:3.1/AV:N/AC:L", v.Severity)
	}

	// When Package.Source has the identical (Name, Kind) as Package, each
	// matching vulnerability must be returned exactly once.
	sameSrc := makeRec("pkg-2", "libfoo", types.BinaryPackage, func(r *claircore.IndexRecord) {
		r.Package.Source = &claircore.Package{Name: "libfoo", Kind: types.BinaryPackage}
	})
	gotSame, err := s.Get(context.Background(), []*claircore.IndexRecord{sameSrc}, datastore.GetOpts{})
	require.NoError(t, err)
	assert.Equal(t, []string{"CVE-BIN"}, vulnNames(gotSame["pkg-2"]))
}

func TestGetMatchConstraints(t *testing.T) {
	cpeA := cpe.MustUnbind("cpe:2.3:o:redhat:enterprise_linux:9:*:*:*:*:*:*:*")
	cpeB := cpe.MustUnbind("cpe:2.3:o:redhat:enterprise_linux:8:*:*:*:*:*:*:*")

	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"u": {
			makeVuln("CVE-MATCH", "openssl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Package.Module = "mod1"
				v.FixedInVersion = "1.2.3"
				v.Dist = &claircore.Distribution{
					DID: "rhel", Name: "Red Hat Enterprise Linux", VersionID: "9",
					Version: "9", VersionCodeName: "plow", PrettyName: "RHEL 9",
					Arch: "x86_64", CPE: cpeA,
				}
				v.Repo = &claircore.Repository{Name: "repo-a", Key: "rhel-cpe-repository", URI: "https://rh.example"}
			}),
			makeVuln("CVE-MOD", "openssl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Package.Module = "mod2"
				v.FixedInVersion = "1.2.3"
				v.Dist = &claircore.Distribution{DID: "rhel", VersionID: "9", CPE: cpeA}
				v.Repo = &claircore.Repository{Name: "repo-a", Key: "rhel-cpe-repository"}
			}),
			makeVuln("CVE-DIST", "openssl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Package.Module = "mod1"
				v.FixedInVersion = "1.2.3"
				v.Dist = &claircore.Distribution{DID: "rhel", VersionID: "8", CPE: cpeB}
				v.Repo = &claircore.Repository{Name: "repo-a", Key: "rhel-cpe-repository"}
			}),
			makeVuln("CVE-REPO", "openssl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Package.Module = "mod1"
				v.FixedInVersion = "1.2.3"
				v.Dist = &claircore.Distribution{DID: "rhel", VersionID: "9", CPE: cpeA}
				v.Repo = &claircore.Repository{Name: "repo-b", Key: "other"}
			}),
			makeVuln("CVE-NOFIX", "openssl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Package.Module = "mod1"
				v.FixedInVersion = ""
				v.Dist = &claircore.Distribution{DID: "rhel", VersionID: "9", CPE: cpeA}
				v.Repo = &claircore.Repository{Name: "repo-a", Key: "rhel-cpe-repository"}
			}),
		},
	})

	rec := makeRec("pkg-1", "openssl", types.BinaryPackage, func(r *claircore.IndexRecord) {
		r.Package.Module = "mod1"
		r.Distribution = &claircore.Distribution{
			DID: "rhel", Name: "Red Hat Enterprise Linux", VersionID: "9",
			Version: "9", VersionCodeName: "plow", PrettyName: "RHEL 9",
			Arch: "x86_64", CPE: cpeA,
		}
		r.Repository = &claircore.Repository{Name: "repo-a", Key: "rhel-cpe-repository"}
	})

	got, err := s.Get(context.Background(), []*claircore.IndexRecord{rec}, datastore.GetOpts{
		Matchers: []driver.MatchConstraint{
			driver.PackageModule,
			driver.DistributionDID,
			driver.DistributionName,
			driver.DistributionVersionID,
			driver.DistributionVersion,
			driver.DistributionVersionCodeName,
			driver.DistributionPrettyName,
			driver.DistributionArch,
			driver.DistributionCPE,
			driver.RepositoryName,
			driver.RepositoryKey,
			driver.HasFixedInVersion,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"CVE-MATCH"}, vulnNames(got["pkg-1"]))
}

func TestGetOptsVulnerableFilterAndErrorPropagation(t *testing.T) {
	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"rhel": {
			makeVuln("CVE-KEEP", "curl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.FixedInVersion = "8.0"
			}),
			makeVuln("CVE-DROP", "curl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.FixedInVersion = "7.0"
			}),
		},
	})

	rec := makeRec("pkg-curl", "curl", types.BinaryPackage, nil)

	t.Run("filters rejected candidates before display fill", func(t *testing.T) {
		var sawEmptyDisplay bool
		got, err := s.Get(context.Background(), []*claircore.IndexRecord{rec}, datastore.GetOpts{
			Vulnerable: func(_ context.Context, _ *claircore.IndexRecord, v *claircore.Vulnerability) (bool, error) {
				if v.Description == "" && v.Links == "" && v.Severity == "" {
					sawEmptyDisplay = true
				}
				return v.Name == "CVE-KEEP", nil
			},
		})
		require.NoError(t, err)
		assert.True(t, sawEmptyDisplay, "opts.Vulnerable should run before display decompression")
		require.Len(t, got["pkg-curl"], 1)
		assert.Equal(t, "CVE-KEEP", got["pkg-curl"][0].Name)
		assert.Equal(t, "desc-CVE-KEEP", got["pkg-curl"][0].Description)
		assert.Equal(t, "https://example.invalid/CVE-KEEP", got["pkg-curl"][0].Links)
	})

	t.Run("propagates error from Vulnerable callback", func(t *testing.T) {
		sentinel := errors.New("matcher boom")
		_, err := s.Get(context.Background(), []*claircore.IndexRecord{rec}, datastore.GetOpts{
			Vulnerable: func(_ context.Context, _ *claircore.IndexRecord, _ *claircore.Vulnerability) (bool, error) {
				return false, sentinel
			},
		})
		require.ErrorIs(t, err, sentinel)
	})
}

func TestGetUnionsMultipleRecordsSharingPackageID(t *testing.T) {
	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"rhel": {
			makeVuln("CVE-REPO-1", "glibc", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Repo = &claircore.Repository{Name: "cpe-1", Key: "rhel-cpe-repository"}
			}),
			makeVuln("CVE-REPO-2", "glibc", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Repo = &claircore.Repository{Name: "cpe-2", Key: "rhel-cpe-repository"}
			}),
		},
	})

	// Two IndexRecords for the same Package.ID with different CPE repos, plus a
	// duplicate record to verify ID deduplication.
	recs := []*claircore.IndexRecord{
		makeRec("pkg-42", "glibc", types.BinaryPackage, func(r *claircore.IndexRecord) {
			r.Repository = &claircore.Repository{Name: "cpe-1", Key: "rhel-cpe-repository"}
		}),
		makeRec("pkg-42", "glibc", types.BinaryPackage, func(r *claircore.IndexRecord) {
			r.Repository = &claircore.Repository{Name: "cpe-2", Key: "rhel-cpe-repository"}
		}),
		makeRec("pkg-42", "glibc", types.BinaryPackage, func(r *claircore.IndexRecord) {
			r.Repository = &claircore.Repository{Name: "cpe-1", Key: "rhel-cpe-repository"}
		}),
	}

	got, err := s.Get(context.Background(), recs, datastore.GetOpts{
		Matchers: []driver.MatchConstraint{driver.RepositoryName, driver.RepositoryKey},
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"CVE-REPO-1", "CVE-REPO-2"}, vulnNames(got["pkg-42"]))
}

func TestVersionFiltering(t *testing.T) {
	mkRange := func(kind string, lo, hi [10]int32) *claircore.Range {
		return &claircore.Range{
			Lower: claircore.Version{Kind: kind, V: lo},
			Upper: claircore.Version{Kind: kind, V: hi},
		}
	}
	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"osv": {
			makeVuln("CVE-IN", "django", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Range = mkRange("pep440", [10]int32{3, 0}, [10]int32{3, 2})
			}),
			makeVuln("CVE-UPPER-EXCL", "django", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Range = mkRange("pep440", [10]int32{2, 0}, [10]int32{3, 1})
			}),
			makeVuln("CVE-OTHER-KIND", "django", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Range = mkRange("semver", [10]int32{3, 0}, [10]int32{4, 0})
			}),
			makeVuln("CVE-NORANGE", "django", types.BinaryPackage, nil),
		},
	})

	rec := makeRec("pkg-dj", "django", types.BinaryPackage, func(r *claircore.IndexRecord) {
		r.Package.NormalizedVersion = claircore.Version{Kind: "pep440", V: [10]int32{3, 1}}
	})
	got, err := s.Get(context.Background(), []*claircore.IndexRecord{rec}, datastore.GetOpts{VersionFiltering: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"CVE-IN"}, vulnNames(got["pkg-dj"]))
}

func TestAliasesAndSelfPreserved(t *testing.T) {
	a1 := claircore.Alias{Space: unique.Make("cve"), Name: "CVE-2025-0001"}
	a2 := claircore.Alias{Space: unique.Make("ghsa"), Name: "GHSA-xxxx"}
	self := claircore.Alias{Space: unique.Make("rhsa"), Name: "RHSA-2025:0001"}

	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"u": {
			makeVuln("RHSA-2025:0001", "bash", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Aliases = []claircore.Alias{a1, a2}
				v.Self = self
				v.Invert = true
			}),
		},
	})

	got, err := s.Get(context.Background(), []*claircore.IndexRecord{makeRec("p1", "bash", types.BinaryPackage, nil)}, datastore.GetOpts{})
	require.NoError(t, err)
	require.Len(t, got["p1"], 1)
	assert.Equal(t, []claircore.Alias{a1, a2}, got["p1"][0].Aliases)
	assert.Equal(t, self, got["p1"][0].Self)
	assert.True(t, got["p1"][0].Invert)
}

func TestEnrichment(t *testing.T) {
	s, _ := newTestStore(t, nil)
	ctx := context.Background()

	_, err := s.UpdateEnrichments(ctx, "epss", "fp-1", []driver.EnrichmentRecord{
		{Tags: []string{"CVE-1", "CVE-1-alt"}, Enrichment: []byte(`{"score":0.9}`)},
		{Tags: []string{"CVE-2"}, Enrichment: []byte(`{"score":0.1}`)},
	})
	require.NoError(t, err)

	got, err := s.GetEnrichment(ctx, "epss", []string{"CVE-999", "CVE-1-alt"})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, `{"score":0.9}`, string(got[0].Enrichment))

	miss, err := s.GetEnrichment(ctx, "epss", []string{"CVE-999"})
	require.NoError(t, err)
	assert.Empty(t, miss)

	wrongKind, err := s.GetEnrichment(ctx, "nvd", []string{"CVE-1"})
	require.NoError(t, err)
	assert.Empty(t, wrongKind)
}

func TestDistributionsMatchesPostgresSemantics(t *testing.T) {
	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"rhel-vex": {
			makeVuln("CVE-RHEL9", "kernel", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Repo = &claircore.Repository{Name: "cpe:2.3:o:redhat:enterprise_linux:9:*:*:*:*:*:*:*"}
			}),
			makeVuln("CVE-RHEL10-0", "kernel", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Repo = &claircore.Repository{Name: "cpe:2.3:o:redhat:enterprise_linux:10.0:*:*:*:*:*:*:*"}
			}),
			makeVuln("CVE-RHEL10-1", "kernel", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Repo = &claircore.Repository{Name: "cpe:2.3:o:redhat:enterprise_linux:10.1:*:*:*:*:*:*:*"}
			}),
			makeVuln("CVE-RHEL-BAD", "kernel", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Repo = &claircore.Repository{Name: "cpe:2.3:o:redhat:enterprise_linux:%:*:*:*:*:*:*:*"}
			}),
			makeVuln("CVE-HB", "curl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Repo = &claircore.Repository{Name: "cpe:2.3:a:redhat:hummingbird:1:*:*:*:*:*:*:*"}
			}),
		},
		"os-distros": {
			makeVuln("CVE-UBU", "openssl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Dist = &claircore.Distribution{DID: "ubuntu", VersionID: "22.04", Version: "22.04 (Jammy)"}
			}),
			makeVuln("CVE-ALP17", "musl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Dist = &claircore.Distribution{DID: "alpine", Version: "3.17"}
			}),
			makeVuln("CVE-ALP18", "musl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Dist = &claircore.Distribution{DID: "alpine", Version: "3.18"}
			}),
			makeVuln("CVE-DEB", "glibc", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Dist = &claircore.Distribution{DID: "debian", VersionID: "10", Version: "10 (buster)"}
			}),
		},
	})

	dists, err := s.Distributions(context.Background())
	require.NoError(t, err)
	assert.ElementsMatch(t, []claircore.Distribution{
		{DID: "rhel", VersionID: "9", Version: "9"},
		{DID: "rhel", VersionID: "10", Version: "10"},
		{DID: "hummingbird"},
		{DID: "ubuntu", VersionID: "22.04", Version: "22.04 (Jammy)"},
		{DID: "alpine", Version: "3.17"},
		{DID: "alpine", Version: "3.18"},
		{DID: "debian", VersionID: "10", Version: "10 (buster)"},
	}, dists)
}

func TestPartialReupdateAndDeleteUpdateOperations(t *testing.T) {
	ctx := context.Background()
	s, dir := newTestStore(t, nil)

	refA, err := s.UpdateVulnerabilities(ctx, "upd-a", "fp-a1", []*claircore.Vulnerability{
		makeVuln("CVE-A1", "pkg", types.BinaryPackage, func(v *claircore.Vulnerability) {
			v.Dist = &claircore.Distribution{DID: "alpine", Version: "3.18"}
		}),
	})
	require.NoError(t, err)
	refB, err := s.UpdateVulnerabilities(ctx, "upd-b", "fp-b1", []*claircore.Vulnerability{
		makeVuln("CVE-B1", "pkg", types.BinaryPackage, func(v *claircore.Vulnerability) {
			v.Dist = &claircore.Distribution{DID: "debian", VersionID: "12"}
		}),
	})
	require.NoError(t, err)

	// Re-update upd-a only; upd-b must survive and old upd-a blob must be unlinked.
	refA2, err := s.UpdateVulnerabilities(ctx, "upd-a", "fp-a2", []*claircore.Vulnerability{
		makeVuln("CVE-A2", "pkg", types.BinaryPackage, func(v *claircore.Vulnerability) {
			v.Dist = &claircore.Distribution{DID: "alpine", Version: "3.19"}
		}),
	})
	require.NoError(t, err)
	assert.NotEqual(t, refA, refA2)

	got, err := s.Get(ctx, []*claircore.IndexRecord{makeRec("p1", "pkg", types.BinaryPackage, nil)}, datastore.GetOpts{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"CVE-A2", "CVE-B1"}, vulnNames(got["p1"]))

	// Only 2 blob files should exist on disk (old upd-a blob released immediately).
	blobs, err := filepath.Glob(filepath.Join(dir, "inmem-*.blob"))
	require.NoError(t, err)
	assert.Len(t, blobs, 2)
	cols, err := filepath.Glob(filepath.Join(dir, "inmem-cols-*.col"))
	require.NoError(t, err)
	assert.Len(t, cols, 2)
	assert.Positive(t, s.Stats().ColsOffHeap)

	// Delete upd-b operation -> fragment and its blob must be pruned.
	deleted, err := s.DeleteUpdateOperations(ctx, refB)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)

	got, err = s.Get(ctx, []*claircore.IndexRecord{makeRec("p1", "pkg", types.BinaryPackage, nil)}, datastore.GetOpts{})
	require.NoError(t, err)
	assert.Equal(t, []string{"CVE-A2"}, vulnNames(got["p1"]))
	assert.Equal(t, 1, s.Stats().Fragments)

	dists, err := s.Distributions(ctx)
	require.NoError(t, err)
	assert.Equal(t, []claircore.Distribution{{DID: "alpine", Version: "3.19"}}, dists)

	blobs, err = filepath.Glob(filepath.Join(dir, "inmem-*.blob"))
	require.NoError(t, err)
	assert.Len(t, blobs, 1)
	cols, err = filepath.Glob(filepath.Join(dir, "inmem-cols-*.col"))
	require.NoError(t, err)
	assert.Len(t, cols, 1)
}

func TestSkipNoPackageNameAndCleanBlobDir(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "inmem-display-stale.blob")
	require.NoError(t, os.WriteFile(stale, []byte("junk"), 0o600))
	staleCols := filepath.Join(dir, "inmem-cols-stale.col")
	require.NoError(t, os.WriteFile(staleCols, []byte("junk"), 0o600))
	unrelated := filepath.Join(dir, "keep-me.txt")
	require.NoError(t, os.WriteFile(unrelated, []byte("keep"), 0o600))

	s, err := NewMatcherStore(Options{BlobDir: dir, CleanBlobDir: true})
	require.NoError(t, err)
	defer s.Close()

	_, err = os.Stat(stale)
	assert.True(t, os.IsNotExist(err), "stale blob should be cleaned on startup")
	_, err = os.Stat(staleCols)
	assert.True(t, os.IsNotExist(err), "stale cols file should be cleaned on startup")
	_, err = os.Stat(unrelated)
	assert.NoError(t, err, "unrelated files must not be removed")

	ctx := context.Background()
	_, err = s.UpdateVulnerabilities(ctx, "u", "fp", []*claircore.Vulnerability{
		{Name: "CVE-NOPKG"},
		makeVuln("CVE-EMPTY", "", types.BinaryPackage, nil),
		makeVuln("CVE-OK", "zlib", types.BinaryPackage, nil),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, s.Stats().Rows)

	initd, err := s.Initialized(ctx)
	require.NoError(t, err)
	assert.True(t, initd)
}

func TestConcurrentGetAndUpdateNoRaceOrMunmapCrash(t *testing.T) {
	dir := t.TempDir()
	s, err := NewMatcherStore(Options{BlobDir: dir})
	require.NoError(t, err)

	ctx := context.Background()
	makeBatch := func(gen int) []*claircore.Vulnerability {
		vs := make([]*claircore.Vulnerability, 0, 20)
		for i := range 20 {
			vs = append(vs, makeVuln(
				fmt.Sprintf("CVE-%d-%d", gen, i),
				fmt.Sprintf("pkg-%d", i%5),
				types.BinaryPackage,
				func(v *claircore.Vulnerability) {
					v.Description = fmt.Sprintf("long description payload gen=%d idx=%d", gen, i)
					v.Dist = &claircore.Distribution{DID: "debian", VersionID: "12"}
				},
			))
		}
		return vs
	}

	_, err = s.UpdateVulnerabilities(ctx, "u1", "fp-0", makeBatch(0))
	require.NoError(t, err)
	_, err = s.UpdateEnrichments(ctx, "epss", "fp-0", []driver.EnrichmentRecord{
		{Tags: []string{"CVE-0-0"}, Enrichment: []byte(`{"score":0.5}`)},
	})
	require.NoError(t, err)

	var stop atomic.Bool
	var wg sync.WaitGroup

	// Readers continuously read vulnerabilities (triggering mmap display
	// decompression), enrichments, distributions, and stats.
	for r := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			recs := []*claircore.IndexRecord{
				makeRec("p0", "pkg-0", types.BinaryPackage, nil),
				makeRec("p1", fmt.Sprintf("pkg-%d", id%5), types.BinaryPackage, nil),
			}
			for !stop.Load() {
				got, err := s.Get(ctx, recs, datastore.GetOpts{
					Vulnerable: func(_ context.Context, _ *claircore.IndexRecord, _ *claircore.Vulnerability) (bool, error) {
						return true, nil
					},
				})
				if !assert.NoError(t, err) {
					return
				}
				for _, vs := range got {
					for _, v := range vs {
						_ = v.Description
					}
				}
				_, err = s.GetEnrichment(ctx, "epss", []string{"CVE-0-0"})
				if !assert.NoError(t, err) {
					return
				}
				_, err = s.Distributions(ctx)
				if !assert.NoError(t, err) {
					return
				}
				_ = s.Stats()
			}
		}(r)
	}
	// Ensure readers drain even if a writer assertion fails early.
	t.Cleanup(func() {
		s.Close()
		stop.Store(true)
		wg.Wait()
	})

	// Writer rapidly swaps fragments (unmapping old blobs once readers drain).
	for gen := 1; gen <= 40; gen++ {
		_, err := s.UpdateVulnerabilities(ctx, "u1", driver.Fingerprint(fmt.Sprintf("fp-%d", gen)), makeBatch(gen))
		require.NoError(t, err)
		_, err = s.UpdateEnrichments(ctx, "epss", driver.Fingerprint(fmt.Sprintf("fp-%d", gen)), []driver.EnrichmentRecord{
			{Tags: []string{"CVE-0-0"}, Enrichment: []byte(fmt.Sprintf(`{"gen":%d}`, gen))},
		})
		require.NoError(t, err)
	}

	// Close while readers are still active, then stop and drain readers.
	s.Close()
	stop.Store(true)
	wg.Wait()

	// Every mmap blob must be unmapped and removed once Close + readers finish.
	blobs, err := filepath.Glob(filepath.Join(dir, "inmem-*.blob"))
	require.NoError(t, err)
	assert.Empty(t, blobs, "all blob files should be released after Close and reader drain")
	cols, err := filepath.Glob(filepath.Join(dir, "inmem-cols-*.col"))
	require.NoError(t, err)
	assert.Empty(t, cols, "all cols files should be released after Close and reader drain")
}

func TestParseColsValidation(t *testing.T) {
	validHeader := func() []byte {
		buf := make([]byte, colsMetaSize+16)
		copy(buf[0:8], colsMagic)
		buf[8] = colsVersion
		buf[12] = hostEndian()
		buf[16] = byte(colSectionCount)
		return buf
	}

	t.Run("truncated file", func(t *testing.T) {
		_, err := parseCols(&mmapRegion{handle: &mmapHandle{data: make([]byte, 16)}}, 16)
		assert.ErrorContains(t, err, "too short")
	})
	t.Run("bad magic", func(t *testing.T) {
		buf := validHeader()
		copy(buf[0:8], "BADMAGIC")
		_, err := parseCols(&mmapRegion{handle: &mmapHandle{data: buf}}, int64(len(buf)))
		assert.ErrorContains(t, err, "invalid columns magic")
	})
	t.Run("bad version", func(t *testing.T) {
		buf := validHeader()
		buf[8] = 99
		_, err := parseCols(&mmapRegion{handle: &mmapHandle{data: buf}}, int64(len(buf)))
		assert.ErrorContains(t, err, "unsupported columns version")
	})
	t.Run("foreign endianness", func(t *testing.T) {
		buf := validHeader()
		buf[12] = 1 - hostEndian()
		_, err := parseCols(&mmapRegion{handle: &mmapHandle{data: buf}}, int64(len(buf)))
		assert.ErrorContains(t, err, "endianness mismatch")
	})
	t.Run("unaligned section offset", func(t *testing.T) {
		buf := validHeader()
		buf[colsHeaderSize] = byte((colsMetaSize + 3) & 0xff)
		buf[colsHeaderSize+1] = byte((colsMetaSize + 3) >> 8)
		buf[colsHeaderSize+8] = 1
		_, err := parseCols(&mmapRegion{handle: &mmapHandle{data: buf}}, int64(len(buf)))
		assert.ErrorContains(t, err, "unaligned")
	})
	t.Run("out of bounds section", func(t *testing.T) {
		buf := validHeader()
		buf[colsHeaderSize] = byte(colsMetaSize & 0xff)
		buf[colsHeaderSize+1] = byte(colsMetaSize >> 8)
		buf[colsHeaderSize+8] = 2 // 2 * 16B = 32B > 16B trailing data
		_, err := parseCols(&mmapRegion{handle: &mmapHandle{data: buf}}, int64(len(buf)))
		assert.ErrorContains(t, err, "out of bounds")
	})
	t.Run("nrows mismatch against section count", func(t *testing.T) {
		buf := validHeader()
		buf[20] = 5 // header claims nrows = 5, sections have count = 0
		_, err := parseCols(&mmapRegion{handle: &mmapHandle{data: buf}}, int64(len(buf)))
		assert.ErrorContains(t, err, "!= nrows")
	})
	t.Run("rowDetails length mismatch", func(t *testing.T) {
		buf := validHeader()
		buf[20] = 1
		buf[colsHeaderSize] = byte(colsMetaSize & 0xff)
		buf[colsHeaderSize+1] = byte(colsMetaSize >> 8)
		buf[colsHeaderSize+8] = 1 // matchRows has 1, rowDetails has 0
		_, err := parseCols(&mmapRegion{handle: &mmapHandle{data: buf}}, int64(len(buf)))
		assert.ErrorContains(t, err, "rowDetails length")
	})
}

func TestGlobalIDUniqueAcrossLiveSwaps(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"upd-a": {makeVuln("CVE-A1", "pkg", types.BinaryPackage, nil)},
		"upd-b": {makeVuln("CVE-B1", "pkg", types.BinaryPackage, nil)},
	})

	rec := []*claircore.IndexRecord{makeRec("p1", "pkg", types.BinaryPackage, nil)}
	before, err := s.Get(ctx, rec, datastore.GetOpts{})
	require.NoError(t, err)
	idsBefore := map[string]string{}
	for _, v := range before["p1"] {
		idsBefore[v.ID] = v.Name
	}

	// Replace upd-a and add upd-c; newly compiled fragments must receive fresh
	// immutable fragment IDs so v.ID cannot collide with prior liveSets.
	_, err = s.UpdateVulnerabilities(ctx, "upd-a", "fp-a2", []*claircore.Vulnerability{
		makeVuln("CVE-A2", "pkg", types.BinaryPackage, nil),
	})
	require.NoError(t, err)
	_, err = s.UpdateVulnerabilities(ctx, "upd-c", "fp-c1", []*claircore.Vulnerability{
		makeVuln("CVE-C1", "pkg", types.BinaryPackage, nil),
	})
	require.NoError(t, err)

	after, err := s.Get(ctx, rec, datastore.GetOpts{})
	require.NoError(t, err)
	for _, v := range after["p1"] {
		if prevName, exists := idsBefore[v.ID]; exists {
			// Only the unchanged upd-b fragment may reuse its ID (same CVE).
			assert.Equal(t, prevName, v.Name, "v.ID %s collided between %s and %s", v.ID, prevName, v.Name)
		}
	}
}

func TestUnknownMatchConstraintReturnsError(t *testing.T) {
	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"u": {makeVuln("CVE-1", "openssl", types.BinaryPackage, nil)},
	})
	_, err := s.Get(context.Background(), []*claircore.IndexRecord{
		makeRec("p1", "openssl", types.BinaryPackage, nil),
	}, datastore.GetOpts{
		Matchers: []driver.MatchConstraint{driver.MatchConstraint(999)},
	})
	require.Error(t, err)
	assert.ErrorContains(t, err, "unknown match constraint")
}

func TestUpdaterFieldPreservedAndInvalidAliasesSkipped(t *testing.T) {
	validAlias := claircore.Alias{Space: unique.Make("cve"), Name: "CVE-2025-1111"}
	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"operation-name": {
			makeVuln("RHSA-1", "curl", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Updater = "rhel-vex-custom"
				v.Aliases = []claircore.Alias{{}, validAlias}
			}),
		},
	})

	got, err := s.Get(context.Background(), []*claircore.IndexRecord{
		makeRec("p1", "curl", types.BinaryPackage, nil),
	}, datastore.GetOpts{})
	require.NoError(t, err)
	require.Len(t, got["p1"], 1)
	assert.Equal(t, "rhel-vex-custom", got["p1"][0].Updater)
	assert.Equal(t, []claircore.Alias{validAlias}, got["p1"][0].Aliases)
}

func TestUpdateOperationBookkeepingAndUnsupportedOps(t *testing.T) {
	ctx := context.Background()
	s, dir := newTestStore(t, nil)

	vRef, err := s.UpdateVulnerabilities(ctx, "shared-name", "fp-v1", []*claircore.Vulnerability{
		makeVuln("CVE-1", "pkg", types.BinaryPackage, nil),
	})
	require.NoError(t, err)
	time.Sleep(2 * time.Millisecond)
	eRef, err := s.UpdateEnrichments(ctx, "shared-name", "fp-e1", []driver.EnrichmentRecord{
		{Tags: []string{"CVE-1"}, Enrichment: []byte(`{"k":1}`)},
	})
	require.NoError(t, err)

	// Wildcard kind == "" must return both ops without overwriting.
	allOps, err := s.GetUpdateOperations(ctx, "")
	require.NoError(t, err)
	assert.Len(t, allOps["shared-name"], 2)

	// Filtered by updater + kind.
	vOps, err := s.GetUpdateOperations(ctx, driver.VulnerabilityKind, "shared-name")
	require.NoError(t, err)
	require.Len(t, vOps["shared-name"], 1)
	assert.Equal(t, vRef, vOps["shared-name"][0].Ref)

	// GetLatestUpdateRefs with wildcard kind == "" returns both.
	latestRefs, err := s.GetLatestUpdateRefs(ctx, "")
	require.NoError(t, err)
	assert.Len(t, latestRefs["shared-name"], 2)

	// GetLatestUpdateRef with wildcard kind == "" returns the newer eRef.
	latest, err := s.GetLatestUpdateRef(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, eRef, latest)

	latestV, err := s.GetLatestUpdateRef(ctx, driver.VulnerabilityKind)
	require.NoError(t, err)
	assert.Equal(t, vRef, latestV)

	// Enrichment replacement & deletion unlinks old blobs.
	eRef2, err := s.UpdateEnrichments(ctx, "shared-name", "fp-e2", []driver.EnrichmentRecord{
		{Tags: []string{"CVE-2"}, Enrichment: []byte(`{"k":2}`)},
	})
	require.NoError(t, err)
	gotE, err := s.GetEnrichment(ctx, "shared-name", []string{"CVE-2"})
	require.NoError(t, err)
	require.Len(t, gotE, 1)
	assert.Equal(t, `{"k":2}`, string(gotE[0].Enrichment))

	deleted, err := s.DeleteUpdateOperations(ctx, eRef2)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	gotE, err = s.GetEnrichment(ctx, "shared-name", []string{"CVE-2"})
	require.NoError(t, err)
	assert.Empty(t, gotE)
	eBlobs, err := filepath.Glob(filepath.Join(dir, "inmem-enrich-*.blob"))
	require.NoError(t, err)
	assert.Empty(t, eBlobs)

	// Unsupported & no-op Updater methods.
	_, err = s.DeltaUpdateVulnerabilities(ctx, "u", "fp", nil, nil)
	assert.Error(t, err)
	_, err = s.GetUpdateDiff(ctx, vRef, eRef)
	assert.Error(t, err)
	gcN, err := s.GC(ctx, 2)
	assert.NoError(t, err)
	assert.Equal(t, int64(0), gcN)
	assert.NoError(t, s.RecordUpdaterStatus(ctx, "u", time.Now(), "fp", nil))
	assert.NoError(t, s.RecordUpdaterSetStatus(ctx, "u", time.Now()))
}

func TestUpdateAbortCancelAndCircuitBreakerAndPostClose(t *testing.T) {
	dir := t.TempDir()
	s, err := NewMatcherStore(Options{BlobDir: dir, MaxRows: 2})
	require.NoError(t, err)

	ctx := context.Background()

	// Iterator error aborts cleanly without leaving temp files.
	_, err = s.UpdateVulnerabilitiesIter(ctx, "u-err", "fp", func(yield func(*claircore.Vulnerability, error) bool) {
		yield(makeVuln("CVE-1", "pkg", types.BinaryPackage, nil), nil)
		yield(nil, errors.New("stream boom"))
	})
	require.ErrorContains(t, err, "stream boom")

	// Canceled context in UpdateEnrichmentsIter aborts cleanly.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = s.UpdateEnrichmentsIter(cctx, "e-cancel", "fp", func(yield func(*driver.EnrichmentRecord, error) bool) {
		yield(&driver.EnrichmentRecord{Tags: []string{"CVE-1"}, Enrichment: []byte("x")}, nil)
	})
	require.ErrorIs(t, err, context.Canceled)

	leftover, err := filepath.Glob(filepath.Join(dir, "inmem-*"))
	require.NoError(t, err)
	assert.Empty(t, leftover, "aborted updates must not leak temp files")

	// Load 2 valid rows (within MaxRows=2).
	_, err = s.UpdateVulnerabilities(ctx, "u-ok", "fp-1", []*claircore.Vulnerability{
		makeVuln("CVE-1", "pkg", types.BinaryPackage, nil),
		makeVuln("CVE-2", "pkg", types.BinaryPackage, nil),
	})
	require.NoError(t, err)

	// Adding another updater pushing total rows > MaxRows=2 must fail while keeping u-ok live.
	_, err = s.UpdateVulnerabilities(ctx, "u-over", "fp-2", []*claircore.Vulnerability{
		makeVuln("CVE-3", "pkg", types.BinaryPackage, nil),
	})
	require.ErrorContains(t, err, "max_rows")
	assert.Equal(t, 2, s.Stats().Rows)

	// Post-Close writes must return error and leave no files on disk.
	s.Close()
	_, err = s.UpdateVulnerabilities(ctx, "u-after", "fp-3", []*claircore.Vulnerability{
		makeVuln("CVE-4", "pkg", types.BinaryPackage, nil),
	})
	require.ErrorContains(t, err, "closed")
	_, err = s.UpdateEnrichments(ctx, "e-after", "fp-3", []driver.EnrichmentRecord{
		{Tags: []string{"CVE-4"}, Enrichment: []byte("x")},
	})
	require.ErrorContains(t, err, "closed")
	n, err := s.DeleteUpdateOperations(ctx, uuid.New())
	require.NoError(t, err)
	assert.Equal(t, int64(0), n)

	leftover, err = filepath.Glob(filepath.Join(dir, "inmem-*"))
	require.NoError(t, err)
	assert.Empty(t, leftover)
}

func TestCanceledEmptyUpdatePreservesLiveData(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"u1": {makeVuln("CVE-KEEP", "openssl", types.BinaryPackage, nil)},
	})
	_, err := s.UpdateEnrichments(ctx, "epss", "fp-e1", []driver.EnrichmentRecord{
		{Tags: []string{"CVE-KEEP"}, Enrichment: []byte(`{"score":0.9}`)},
	})
	require.NoError(t, err)

	cctx, cancel := context.WithCancel(ctx)
	cancel()

	// Empty iterators with a canceled context must fail and preserve live fragments.
	_, err = s.UpdateVulnerabilities(cctx, "u1", "fp-canceled", nil)
	require.ErrorIs(t, err, context.Canceled)
	_, err = s.UpdateEnrichments(cctx, "epss", "fp-canceled", nil)
	require.ErrorIs(t, err, context.Canceled)

	got, err := s.Get(ctx, []*claircore.IndexRecord{makeRec("p1", "openssl", types.BinaryPackage, nil)}, datastore.GetOpts{})
	require.NoError(t, err)
	assert.Equal(t, []string{"CVE-KEEP"}, vulnNames(got["p1"]))
	gotE, err := s.GetEnrichment(ctx, "epss", []string{"CVE-KEEP"})
	require.NoError(t, err)
	require.Len(t, gotE, 1)
	assert.Equal(t, `{"score":0.9}`, string(gotE[0].Enrichment))
}

func TestEnrichmentTagSliceIsolation(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t, nil)

	// Simulate an iterator that reuses the same backing slice for Tags.
	tagsBuf := []string{"CVE-1"}
	_, err := s.UpdateEnrichmentsIter(ctx, "epss", "fp-1", func(yield func(*driver.EnrichmentRecord, error) bool) {
		if !yield(&driver.EnrichmentRecord{Tags: tagsBuf, Enrichment: []byte(`{"n":1}`)}, nil) {
			return
		}
		tagsBuf[0] = "CVE-2"
		yield(&driver.EnrichmentRecord{Tags: tagsBuf, Enrichment: []byte(`{"n":2}`)}, nil)
	})
	require.NoError(t, err)

	got1, err := s.GetEnrichment(ctx, "epss", []string{"CVE-1"})
	require.NoError(t, err)
	require.Len(t, got1, 1)
	assert.Equal(t, []string{"CVE-1"}, got1[0].Tags)

	// Mutating the returned Tags or Enrichment slices must not corrupt subsequent lookups.
	got1[0].Tags[0] = "MUTATED"
	got1[0].Enrichment[0] = 'X'
	got1Again, err := s.GetEnrichment(ctx, "epss", []string{"CVE-1"})
	require.NoError(t, err)
	require.Len(t, got1Again, 1)
	assert.Equal(t, []string{"CVE-1"}, got1Again[0].Tags)
	assert.Equal(t, `{"n":1}`, string(got1Again[0].Enrichment))
}

func TestMaxOffHeapBytesAndVerKindOverflowAndCorruptZstd(t *testing.T) {
	ctx := context.Background()

	t.Run("streaming and total MaxOffHeapBytes limits", func(t *testing.T) {
		dir := t.TempDir()
		s, err := NewMatcherStore(Options{BlobDir: dir, MaxOffHeapBytes: 64})
		require.NoError(t, err)
		defer s.Close()

		// Large incompressible-ish display string trips streaming displayBuilder cap.
		_, err = s.UpdateVulnerabilities(ctx, "u-big", "fp-1", []*claircore.Vulnerability{
			makeVuln("CVE-BIG", "pkg", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Description = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ!@#$%^&*()-_=+[]{}|;:',.<>?/`~"
			}),
		})
		require.ErrorContains(t, err, "max_offheap_bytes")

		// Large enrichment payload trips streaming enrichBuilder cap.
		_, err = s.UpdateEnrichments(ctx, "epss", "fp-2", []driver.EnrichmentRecord{
			{Tags: []string{"CVE-BIG"}, Enrichment: []byte("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ!@#$%^&*()-_=+[]{}|;:',.<>?/`~")},
		})
		require.ErrorContains(t, err, "max_offheap_bytes")

		leftover, err := filepath.Glob(filepath.Join(dir, "inmem-*"))
		require.NoError(t, err)
		assert.Empty(t, leftover, "rejected updates must clean up temp files")
	})

	t.Run("verKind dictionary overflow", func(t *testing.T) {
		s, _ := newTestStore(t, nil)
		vs := make([]*claircore.Vulnerability, 0, 129)
		for i := range 129 {
			kind := fmt.Sprintf("kind-%03d", i)
			vs = append(vs, makeVuln(fmt.Sprintf("CVE-%d", i), "pkg", types.BinaryPackage, func(v *claircore.Vulnerability) {
				v.Range = &claircore.Range{
					Lower: claircore.Version{Kind: kind, V: [10]int32{1}},
					Upper: claircore.Version{Kind: kind, V: [10]int32{2}},
				}
			}))
		}
		_, err := s.UpdateVulnerabilities(ctx, "u-overflow", "fp", vs)
		require.ErrorContains(t, err, "verKind dictionary overflow")
	})

	t.Run("corrupted zstd decode errors propagate", func(t *testing.T) {
		corruptDisp := &displayStore{
			blob: &blockBlob{
				region:   &mmapRegion{handle: &mmapHandle{data: []byte("not-valid-zstd-bytes")}},
				blockOff: []int64{0, 20},
			},
			descRefs: []blockRef{{block: 0, off: 0, ln: 10}},
		}
		_, err := corruptDisp.description(0)
		require.ErrorContains(t, err, "decoding display blob")

		corruptEnrich := &enrichStore{
			blob: &blockBlob{
				region:   &mmapRegion{handle: &mmapHandle{data: []byte("not-valid-zstd-bytes")}},
				blockOff: []int64{0, 20},
			},
			recs:   []blockRef{{block: 0, off: 0, ln: 20}},
			tagIdx: map[string]int32{"CVE-1": 0},
		}
		_, err = corruptEnrich.GetEnrichment([]string{"CVE-1"})
		require.ErrorContains(t, err, "decoding enrichment record")
	})
}

func TestBatchPublishAtomicityAndRelease(t *testing.T) {
	ctx := context.Background()
	s, dir := newTestStore(t, map[string][]*claircore.Vulnerability{
		"upd-a": {makeVuln("CVE-A1", "pkg", types.BinaryPackage, nil)},
		"upd-b": {makeVuln("CVE-B1", "pkg", types.BinaryPackage, nil)},
	})
	_, err := s.UpdateEnrichments(ctx, "epss", "fp-e1", []driver.EnrichmentRecord{
		{Tags: []string{"CVE-A1"}, Enrichment: []byte(`{"v":1}`)},
	})
	require.NoError(t, err)

	rec := []*claircore.IndexRecord{makeRec("p1", "pkg", types.BinaryPackage, nil)}

	s.BeginBatch()
	_, err = s.UpdateVulnerabilities(ctx, "upd-a", "fp-a2", []*claircore.Vulnerability{
		makeVuln("CVE-A2", "pkg", types.BinaryPackage, nil),
	})
	require.NoError(t, err)
	_, err = s.UpdateEnrichments(ctx, "epss", "fp-e2", []driver.EnrichmentRecord{
		{Tags: []string{"CVE-A2"}, Enrichment: []byte(`{"v":2}`)},
	})
	require.NoError(t, err)

	// Mid-batch reads must still see the consistent V1 snapshot (no mixed V2-epss + V1-upd-b).
	midV, err := s.Get(ctx, rec, datastore.GetOpts{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"CVE-A1", "CVE-B1"}, vulnNames(midV["p1"]))
	midE, err := s.GetEnrichment(ctx, "epss", []string{"CVE-A2"})
	require.NoError(t, err)
	assert.Empty(t, midE)

	_, err = s.UpdateVulnerabilities(ctx, "upd-b", "fp-b2", []*claircore.Vulnerability{
		makeVuln("CVE-B2", "pkg", types.BinaryPackage, nil),
	})
	require.NoError(t, err)

	// EndBatch atomically publishes all staged fragments and unlinks replaced files.
	s.EndBatch()

	afterV, err := s.Get(ctx, rec, datastore.GetOpts{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"CVE-A2", "CVE-B2"}, vulnNames(afterV["p1"]))
	afterE, err := s.GetEnrichment(ctx, "epss", []string{"CVE-A2"})
	require.NoError(t, err)
	require.Len(t, afterE, 1)
	assert.Equal(t, `{"v":2}`, string(afterE[0].Enrichment))

	// Replaced upd-a, upd-b, and epss old files must be unlinked immediately.
	cols, err := filepath.Glob(filepath.Join(dir, "inmem-cols-*.col"))
	require.NoError(t, err)
	assert.Len(t, cols, 2)
	eBlobs, err := filepath.Glob(filepath.Join(dir, "inmem-enrich-*.blob"))
	require.NoError(t, err)
	assert.Len(t, eBlobs, 1)
}

func TestCheckLimitsEmptyUpdaterKeyDoesNotBypassLimit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := NewMatcherStore(Options{BlobDir: dir, MaxOffHeapBytes: 2048})
	require.NoError(t, err)
	defer s.Close()

	// Store a vulnerability fragment under the empty updater key "".
	_, err = s.UpdateVulnerabilities(ctx, "", "fp-v1", []*claircore.Vulnerability{
		makeVuln("CVE-EMPTY-KEY", "pkg", types.BinaryPackage, nil),
	})
	require.NoError(t, err)
	used := s.Stats().ColsOffHeap + s.Stats().DisplayOffHeap

	// Tighten MaxOffHeapBytes to just above current vuln bytes, then attempt an
	// enrichment update — it must NOT skip the "" vulnerability fragment!
	s.opts.MaxOffHeapBytes = used + 5
	_, err = s.UpdateEnrichments(ctx, "epss", "fp-e1", []driver.EnrichmentRecord{
		{Tags: []string{"CVE-1"}, Enrichment: []byte("payload-exceeding-5-bytes-easily")},
	})
	require.ErrorContains(t, err, "max_offheap_bytes")
}

func TestByteBlockCacheBudgetAndOversizedBypass(t *testing.T) {
	c, err := newByteBlockCache(100, 30, 16)
	require.NoError(t, err)

	// Oversized entry (>16B) must bypass cache completely.
	c.Add(blockCacheKey{blobID: 1, block: 0}, make([]byte, 20))
	_, ok := c.Get(blockCacheKey{blobID: 1, block: 0})
	assert.False(t, ok, "oversized block should bypass cache")
	assert.Equal(t, int64(0), c.curBytes)

	// Normal entries obey the 30B total budget via LRU eviction.
	c.Add(blockCacheKey{blobID: 1, block: 1}, make([]byte, 12))
	c.Add(blockCacheKey{blobID: 1, block: 2}, make([]byte, 12))
	assert.Equal(t, int64(24), c.curBytes)
	c.Add(blockCacheKey{blobID: 1, block: 3}, make([]byte, 12))
	assert.LessOrEqual(t, c.curBytes, int64(30))
	_, ok1 := c.Get(blockCacheKey{blobID: 1, block: 1})
	_, ok3 := c.Get(blockCacheKey{blobID: 1, block: 3})
	assert.False(t, ok1, "oldest block should be evicted to honor byte budget")
	assert.True(t, ok3, "newest block should remain cached")
}

func TestDisplayDedupByteBudgetAndExactness(t *testing.T) {
	d, err := newDisplayDedup(20)
	require.NoError(t, err)

	id1, isNew := d.id("aaaaaaaaaa") // 10B
	assert.True(t, isNew)
	id1Again, isNew := d.id("aaaaaaaaaa")
	assert.False(t, isNew)
	assert.Equal(t, id1, id1Again)

	_, isNew = d.id("bbbbbbbbbb") // 10B (total 20B)
	assert.True(t, isNew)
	_, isNew = d.id("cccccccccc") // 10B -> evicts aaaaaaaaaa to stay <=20B
	assert.True(t, isNew)
	assert.LessOrEqual(t, d.curBytes, int64(20))

	// Evicted string receives a fresh valid ID rather than colliding.
	id4, isNew := d.id("aaaaaaaaaa")
	assert.True(t, isNew)
	assert.NotEqual(t, id1, id4)
}

func TestExactDuplicateFeedRowsDeduplicatedAndDistinctRangesPreserved(t *testing.T) {
	mkRange := func(lo, hi int32) *claircore.Range {
		return &claircore.Range{
			Lower: claircore.Version{Kind: "semver", V: [10]int32{lo}},
			Upper: claircore.Version{Kind: "semver", V: [10]int32{hi}},
		}
	}
	v1 := makeVuln("CVE-DUP", "openssl", types.BinaryPackage, func(v *claircore.Vulnerability) {
		v.Range = mkRange(1, 2)
	})
	v1Dup := makeVuln("CVE-DUP", "openssl", types.BinaryPackage, func(v *claircore.Vulnerability) {
		v.Range = mkRange(1, 2)
	})
	v2DiffRange := makeVuln("CVE-DUP", "openssl", types.BinaryPackage, func(v *claircore.Vulnerability) {
		v.Range = mkRange(3, 4)
	})

	s, _ := newTestStore(t, map[string][]*claircore.Vulnerability{
		"upd": {v1, v1Dup, v2DiffRange},
	})
	assert.Equal(t, 2, s.Stats().Rows, "exact duplicate row must be deduplicated while differing range stays")

	rec := makeRec("pkg-1", "openssl", types.BinaryPackage, nil)
	got, err := s.Get(context.Background(), []*claircore.IndexRecord{rec}, datastore.GetOpts{})
	require.NoError(t, err)
	require.Len(t, got["pkg-1"], 2)
	assert.Equal(t, []string{"CVE-DUP", "CVE-DUP"}, vulnNames(got["pkg-1"]))
}

func TestActiveConstraintsFilterKey(t *testing.T) {
	needDist, needRepo, needMod := activeConstraints([]driver.MatchConstraint{driver.DistributionDID})
	assert.True(t, needDist)
	assert.False(t, needRepo)
	assert.False(t, needMod)

	needDist, needRepo, needMod = activeConstraints([]driver.MatchConstraint{driver.RepositoryKey, driver.PackageModule})
	assert.False(t, needDist)
	assert.True(t, needRepo)
	assert.True(t, needMod)
}
