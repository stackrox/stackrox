package vuln

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/klauspost/compress/zstd"
	"github.com/quay/claircore"
	"github.com/quay/claircore/datastore"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/quay/claircore/libvuln/updates"
	"github.com/quay/claircore/test"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/scanner/datastore/postgres/mocks"
	"github.com/stackrox/rox/scanner/updater/jsonblob"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var _ updates.LockSource = (*testLocker)(nil)

type testLocker struct {
	locker updates.LockSource
	fail   bool
}

func (t *testLocker) TryLock(ctx context.Context, s string) (context.Context, context.CancelFunc) {
	if t.fail {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx, cancel
	}
	return t.locker.TryLock(ctx, s)
}

func (t *testLocker) Lock(ctx context.Context, s string) (context.Context, context.CancelFunc) {
	if t.fail {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx, cancel
	}
	return t.locker.Lock(ctx, s)
}

func testHTTPServer(t *testing.T, content func(r *http.Request) io.ReadSeeker) (*httptest.Server, time.Time) {
	now, err := http.ParseTime(time.Now().UTC().Format(http.TimeFormat))
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "test-file", now, content(r))
	}))
	t.Cleanup(srv.Close)
	return srv, now
}

func TestMultiBundleUpdate(t *testing.T) {
	// TODO(ROX-26236): Test with zst files, as a chunk of the updater function is currently untested.
	srv, now := testHTTPServer(t, func(r *http.Request) io.ReadSeeker {
		accept := r.Header.Get("X-Scanner-V4-Accept")
		if accept != "application/vnd.stackrox.scanner-v4.multi-bundle+zip" {
			t.Fatalf("X-Scanner-V4-Accept header should be set to application/vnd.stackrox.scanner-v4.multi-bundle+zip for multi-bundle")
		}
		var buf bytes.Buffer
		zipWriter := zip.NewWriter(&buf)
		err := zipWriter.Close()
		if err != nil {
			t.Fatalf("Failed to close zip writer: %v", err)
		}
		// Return an empty ZIP file.
		return bytes.NewReader(buf.Bytes())
	})

	locker := &testLocker{
		locker: updates.NewLocalLockSource(),
	}
	store := mocks.NewMockMatcherStore(gomock.NewController(t))
	metadataStore := mocks.NewMockMatcherMetadataStore(gomock.NewController(t))
	u := &Updater{
		locker:        locker,
		store:         store,
		metadataStore: metadataStore,
		client:        srv.Client(),
		urls:          []string{srv.URL},
		root:          t.TempDir(),
		skipGC:        false,
		importFunc:    func(_ context.Context, _ io.Reader) error { return nil },
		retryDelay:    1 * time.Second,
		retryMax:      1,
		distManager:   newDistManager(store),
	}

	// Skip update and error when unable to get previous update time.
	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(time.Time{}, errors.New("err"))
	err := u.Update(test.Logging(t))
	assert.Error(t, err)
	assert.Nil(t, u.KnownDistributions())

	dists := []claircore.Distribution{
		{
			ID: "0",
		},
		{
			ID: "1",
		},
	}

	// Successful update.
	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(now.Add(-time.Minute), nil)
	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(now, nil)
	store.EXPECT().
		GC(gomock.Any(), gomock.Any()).
		Return(int64(0), nil)
	store.EXPECT().
		Distributions(gomock.Any()).
		Return(dists, nil)
	err = u.Update(test.Logging(t))
	assert.NoError(t, err)
	assert.Equal(t, dists, u.KnownDistributions())

	// No update.
	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(now.Add(time.Minute), nil)
	err = u.Update(test.Logging(t))
	assert.NoError(t, err)
	assert.Equal(t, dists, u.KnownDistributions())
}

func TestMultiBundleUpdate_SkipsCleanupWhenNoBundleProcessed(t *testing.T) {
	tests := map[string]struct {
		bundleNames []string
		allowlist   []string
	}{
		"empty archive": {
			bundleNames: nil,
		},
		"every entry filtered out by allowlist": {
			bundleNames: []string{"alpine.json.zst"},
			allowlist:   []string{"not-in-the-archive"},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			srv, now := testHTTPServer(t, func(_ *http.Request) io.ReadSeeker {
				var buf bytes.Buffer
				zw := zip.NewWriter(&buf)
				for _, n := range tc.bundleNames {
					_, err := zw.Create(n)
					require.NoError(t, err)
				}
				require.NoError(t, zw.Close())
				return bytes.NewReader(buf.Bytes())
			})

			ctrl := gomock.NewController(t)
			store := mocks.NewMockMatcherStore(ctrl)
			metadataStore := mocks.NewMockMatcherMetadataStore(ctrl)

			u := &Updater{
				locker:              &testLocker{locker: updates.NewLocalLockSource()},
				store:               store,
				metadataStore:       metadataStore,
				client:              srv.Client(),
				urls:                []string{srv.URL},
				root:                t.TempDir(),
				skipGC:              true,
				importFunc:          func(_ context.Context, _ io.Reader) error { return nil },
				retryDelay:          1 * time.Second,
				retryMax:            1,
				distManager:         newDistManager(store),
				vulnBundleAllowlist: set.NewFrozenSet(tc.allowlist...),
			}

			prevTime := now.Add(-time.Hour)

			// No GetOrSetLastVulnerabilityUpdate (pre-registration/processing), and
			// critically no GCVulnerabilityUpdates call: with zero allowed bundles,
			// nothing should be pre-registered, processed, or cleaned up.
			metadataStore.EXPECT().
				GetLastVulnerabilityUpdate(gomock.Any()).
				Return(prevTime, nil)
			store.EXPECT().
				Distributions(gomock.Any()).
				Return(nil, nil)
			metadataStore.EXPECT().
				GetLastVulnerabilityUpdate(gomock.Any()).
				Return(now, nil)

			err := u.Update(test.Logging(t))
			assert.NoError(t, err)
		})
	}
}

func TestMultiBundleUpdate_PreRegistration(t *testing.T) {
	bundleNames := []string{"alpine.json.zst", "nvd.json.zst", "rhel-vex.json.zst"}
	entryModified, err := http.ParseTime(time.Now().Add(-2 * time.Hour).UTC().Format(http.TimeFormat))
	require.NoError(t, err)

	srv, now := testHTTPServer(t, func(_ *http.Request) io.ReadSeeker {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, name := range bundleNames {
			_, err := zw.CreateHeader(&zip.FileHeader{
				Name:     name,
				Method:   zip.Deflate,
				Modified: entryModified,
			})
			require.NoError(t, err)
		}
		require.NoError(t, zw.Close())
		return bytes.NewReader(buf.Bytes())
	})

	ctrl := gomock.NewController(t)
	store := mocks.NewMockMatcherStore(ctrl)
	metadataStore := mocks.NewMockMatcherMetadataStore(ctrl)

	prevTime := entryModified.Add(-time.Minute)

	u := &Updater{
		locker:        &testLocker{locker: updates.NewLocalLockSource()},
		store:         store,
		metadataStore: metadataStore,
		client:        srv.Client(),
		urls:          []string{srv.URL},
		root:          t.TempDir(),
		skipGC:        true,
		importFunc:    func(_ context.Context, _ io.Reader) error { return nil },
		retryDelay:    1 * time.Second,
		retryMax:      1,
		distManager:   newDistManager(store),
	}

	// GetLastVulnerabilityUpdate at start of runMultiBundleUpdate.
	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(prevTime, nil)

	// Pre-registration phase: GetOrSetLastVulnerabilityUpdate for each bundle.
	// These must all complete before any processing-phase calls.
	preReg := make([]*gomock.Call, len(bundleNames))
	for i, name := range bundleNames {
		preReg[i] = metadataStore.EXPECT().
			GetOrSetLastVulnerabilityUpdate(gomock.Any(), name, prevTime).
			Return(prevTime, nil)
	}

	// Processing phase: each updateBundle calls GetOrSetLastVulnerabilityUpdate.
	// Return entryModified so updateBundle skips actual import (no zst decoding needed).
	// Constrained to happen AFTER all pre-registration calls.
	for _, name := range bundleNames {
		call := metadataStore.EXPECT().
			GetOrSetLastVulnerabilityUpdate(gomock.Any(), name, prevTime).
			Return(entryModified, nil)
		for _, pre := range preReg {
			call.After(pre)
		}
	}

	// GC and Initialized at end of runMultiBundleUpdate.
	metadataStore.EXPECT().
		GCVulnerabilityUpdates(gomock.Any(), gomock.Any(), now).
		Return(nil)
	store.EXPECT().
		Distributions(gomock.Any()).
		Return(nil, nil)
	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(now, nil)

	err = u.Update(test.Logging(t))
	assert.NoError(t, err)
}

func TestUpdateBundle_UsesPerEntryZipModifiedTimestamp(t *testing.T) {
	const bundleName = "alpine.json.zst"

	// Older than the archive zipTime
	entryModified, err := http.ParseTime(time.Now().Add(-2 * time.Hour).UTC().Format(http.TimeFormat))
	require.NoError(t, err)

	srv, now := testHTTPServer(t, func(_ *http.Request) io.ReadSeeker {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:     bundleName,
			Method:   zip.Deflate,
			Modified: entryModified,
		})
		require.NoError(t, err)
		_, err = w.Write([]byte("fake-compressed-content"))
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		return bytes.NewReader(buf.Bytes())
	})
	require.True(t, entryModified.Before(now), "test setup: entry timestamp must be older than the archive zipTime")

	ctrl := gomock.NewController(t)
	store := mocks.NewMockMatcherStore(ctrl)
	metadataStore := mocks.NewMockMatcherMetadataStore(ctrl)

	prevTime := entryModified.Add(-time.Hour)

	u := &Updater{
		locker:        &testLocker{locker: updates.NewLocalLockSource()},
		store:         store,
		metadataStore: metadataStore,
		client:        srv.Client(),
		urls:          []string{srv.URL},
		root:          t.TempDir(),
		skipGC:        true,
		importFunc:    func(_ context.Context, _ io.Reader) error { return nil },
		retryDelay:    1 * time.Second,
		retryMax:      1,
		distManager:   newDistManager(store),
	}

	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(prevTime, nil)

	// Pre-registration phase.
	preReg := metadataStore.EXPECT().
		GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleName, prevTime).
		Return(prevTime, nil)

	// Processing phase: lastTime (prevTime) is before the entry's Modified time, so it runs.
	metadataStore.EXPECT().
		GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleName, prevTime).
		Return(prevTime, nil).
		After(preReg)

	// Saved timestamp is the entry's Modified time, not zipTime.
	metadataStore.EXPECT().
		SetLastVulnerabilityUpdate(gomock.Any(), bundleName, gomock.Cond(func(got time.Time) bool {
			return got.Equal(entryModified)
		})).
		Return(nil)

	// GC and Initialized at end of runMultiBundleUpdate.
	metadataStore.EXPECT().
		GCVulnerabilityUpdates(gomock.Any(), gomock.Any(), now).
		Return(nil)
	store.EXPECT().
		Distributions(gomock.Any()).
		Return(nil, nil)
	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(now, nil)

	err = u.Update(test.Logging(t))
	assert.NoError(t, err)
}

func TestMultiBundleUpdate_UnchangedBundleNotReimported(t *testing.T) {
	const bundleA = "alpine.json.zst"
	const bundleB = "nvd.json.zst"

	buildZip := func(t *testing.T, modA, modB time.Time) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, e := range []struct {
			name string
			mod  time.Time
		}{{bundleA, modA}, {bundleB, modB}} {
			w, err := zw.CreateHeader(&zip.FileHeader{
				Name:     e.name,
				Method:   zip.Deflate,
				Modified: e.mod,
			})
			require.NoError(t, err)
			_, err = w.Write([]byte("fake-compressed-content"))
			require.NoError(t, err)
		}
		require.NoError(t, zw.Close())
		return buf.Bytes()
	}

	var requestCount int
	var zip1, zip2 []byte
	srv, now := testHTTPServer(t, func(_ *http.Request) io.ReadSeeker {
		requestCount++
		if requestCount == 1 {
			return bytes.NewReader(zip1)
		}
		return bytes.NewReader(zip2)
	})

	modA, err := http.ParseTime(now.Add(-3 * time.Hour).Format(http.TimeFormat))
	require.NoError(t, err)
	modB1, err := http.ParseTime(now.Add(-3 * time.Hour).Format(http.TimeFormat))
	require.NoError(t, err)
	modB2, err := http.ParseTime(now.Add(-1 * time.Hour).Format(http.TimeFormat))
	require.NoError(t, err)

	// Cycle 1: both bundles are new. Cycle 2: bundleA's entry is unchanged
	// (still modA), bundleB's entry changed (modB2 > modB1).
	zip1 = buildZip(t, modA, modB1)
	zip2 = buildZip(t, modA, modB2)

	ctrl := gomock.NewController(t)
	store := mocks.NewMockMatcherStore(ctrl)
	metadataStore := mocks.NewMockMatcherMetadataStore(ctrl)

	var importCount int
	u := &Updater{
		locker:        &testLocker{locker: updates.NewLocalLockSource()},
		store:         store,
		metadataStore: metadataStore,
		client:        srv.Client(),
		urls:          []string{srv.URL},
		root:          t.TempDir(),
		skipGC:        true,
		importFunc: func(_ context.Context, _ io.Reader) error {
			importCount++
			return nil
		},
		retryDelay:  1 * time.Second,
		retryMax:    1,
		distManager: newDistManager(store),
	}

	prevTime1 := now.Add(-4 * time.Hour)
	prevTime2 := modA // aggregate MIN after cycle 1, since both bundles landed on modA==modB1.

	gomock.InOrder(
		// Cycle 1: both bundles are new, both import.
		metadataStore.EXPECT().GetLastVulnerabilityUpdate(gomock.Any()).Return(prevTime1, nil),
		metadataStore.EXPECT().GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleA, prevTime1).Return(prevTime1, nil),
		metadataStore.EXPECT().GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleB, prevTime1).Return(prevTime1, nil),
		metadataStore.EXPECT().GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleA, prevTime1).Return(prevTime1, nil),
		metadataStore.EXPECT().SetLastVulnerabilityUpdate(gomock.Any(), bundleA, gomock.Cond(func(got time.Time) bool {
			return got.Equal(modA)
		})).Return(nil),
		metadataStore.EXPECT().GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleB, prevTime1).Return(prevTime1, nil),
		metadataStore.EXPECT().SetLastVulnerabilityUpdate(gomock.Any(), bundleB, gomock.Cond(func(got time.Time) bool {
			return got.Equal(modB1)
		})).Return(nil),
		metadataStore.EXPECT().GCVulnerabilityUpdates(gomock.Any(), gomock.Any(), now).Return(nil),
		store.EXPECT().Distributions(gomock.Any()).Return(nil, nil),
		metadataStore.EXPECT().GetLastVulnerabilityUpdate(gomock.Any()).Return(modA, nil), // Initialized() caches true from here on.

		// Cycle 2: bundleA unchanged (must NOT reimport), bundleB changed (must reimport).
		metadataStore.EXPECT().GetLastVulnerabilityUpdate(gomock.Any()).Return(prevTime2, nil),
		metadataStore.EXPECT().GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleA, prevTime2).Return(modA, nil),
		metadataStore.EXPECT().GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleB, prevTime2).Return(modB1, nil),
		metadataStore.EXPECT().GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleA, prevTime2).Return(modA, nil),
		// No SetLastVulnerabilityUpdate for bundleA: it must be skipped, not reimported.
		metadataStore.EXPECT().GetOrSetLastVulnerabilityUpdate(gomock.Any(), bundleB, prevTime2).Return(modB1, nil),
		metadataStore.EXPECT().SetLastVulnerabilityUpdate(gomock.Any(), bundleB, gomock.Cond(func(got time.Time) bool {
			return got.Equal(modB2)
		})).Return(nil),
		metadataStore.EXPECT().GCVulnerabilityUpdates(gomock.Any(), gomock.Any(), now).Return(nil),
		store.EXPECT().Distributions(gomock.Any()).Return(nil, nil),
		// Initialized() short-circuits on the cached value: no further GetLastVulnerabilityUpdate call.
	)

	require.NoError(t, u.Update(test.Logging(t)))
	assert.Equal(t, 2, importCount, "cycle 1 should import both bundles")

	require.NoError(t, u.Update(test.Logging(t)))
	assert.Equal(t, 3, importCount, "cycle 2 should only reimport the changed bundle (bundleB), not the unchanged bundleA")
}

// bundleZipEntry is a source file inside the test vulnerability zip.
type bundleZipEntry struct {
	name string
	// age is how long before the zip was built the source was last refreshed. It
	// becomes the entry's mtime, which is the per-source update time.
	age time.Duration
}

// bundleUpdateFixture runs the multi-bundle updater against an in-memory
// last_vuln_update table. A test states the zip content and the table content,
// runs update() one or more times, and then checks which bundles were imported
// and what the table holds. Compared to scripting every store call with gomock
// expectations, this keeps multi-cycle tests focused on outcomes.
type bundleUpdateFixture struct {
	t       *testing.T
	updater *Updater
	// zipTime is the HTTP Last-Modified of the zip, i.e. when it was built.
	zipTime time.Time
	// entryTimes holds the mtime of each source file in the zip.
	entryTimes map[string]time.Time
	// table is the fake last_vuln_update table: bundle name -> update time. Tests
	// set its initial content before the first update().
	table map[string]time.Time
	// imported lists the bundles imported by the running update() call.
	imported []string
}

func newBundleUpdateFixture(t *testing.T, entries []bundleZipEntry) *bundleUpdateFixture {
	t.Helper()
	f := &bundleUpdateFixture{
		t:          t,
		entryTimes: make(map[string]time.Time),
		table:      make(map[string]time.Time),
	}

	// The server serves the zip built below, with Last-Modified = zipTime.
	var zipBytes []byte
	srv, zipTime := testHTTPServer(t, func(_ *http.Request) io.ReadSeeker {
		return bytes.NewReader(zipBytes)
	})
	f.zipTime = zipTime

	// Each entry holds its own name as zstd-compressed content, so the fake
	// import below can tell which bundle it was given.
	enc, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = enc.Close() })
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		mtime := zipTime.Add(-e.age)
		f.entryTimes[e.name] = mtime
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Store, Modified: mtime})
		require.NoError(t, err)
		_, err = w.Write(enc.EncodeAll([]byte(e.name), nil))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	zipBytes = buf.Bytes()

	ctrl := gomock.NewController(t)
	store := mocks.NewMockMatcherStore(ctrl)
	store.EXPECT().Distributions(gomock.Any()).Return(nil, nil).AnyTimes()

	// The mocked metadata store behaves like the real one, on f.table.
	metadataStore := mocks.NewMockMatcherMetadataStore(ctrl)
	// The aggregate update time is the oldest bundle time, zero if there is none.
	metadataStore.EXPECT().GetLastVulnerabilityUpdate(gomock.Any()).
		DoAndReturn(func(context.Context) (time.Time, error) {
			var oldest time.Time
			found := false
			for _, ts := range f.table {
				if !found || ts.Before(oldest) {
					oldest, found = ts, true
				}
			}
			return oldest, nil
		}).AnyTimes()
	// Returns the bundle's time, first setting it to the given one if missing.
	metadataStore.EXPECT().GetOrSetLastVulnerabilityUpdate(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, bundle string, ts time.Time) (time.Time, error) {
			if _, ok := f.table[bundle]; !ok {
				f.table[bundle] = ts
			}
			return f.table[bundle], nil
		}).AnyTimes()
	metadataStore.EXPECT().SetLastVulnerabilityUpdate(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, bundle string, ts time.Time) error {
			f.table[bundle] = ts
			return nil
		}).AnyTimes()
	// Clean-up of bundles missing from the zip is not relevant here.
	metadataStore.EXPECT().GCVulnerabilityUpdates(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	f.updater = &Updater{
		locker:        &testLocker{locker: updates.NewLocalLockSource()},
		store:         store,
		metadataStore: metadataStore,
		client:        srv.Client(),
		urls:          []string{srv.URL},
		root:          t.TempDir(),
		skipGC:        true,
		importFunc: func(_ context.Context, r io.Reader) error {
			// r is the decompressed entry content: the bundle's name.
			name, err := io.ReadAll(r)
			if err != nil {
				return err
			}
			f.imported = append(f.imported, string(name))
			return nil
		},
		retryDelay:  1 * time.Second,
		retryMax:    1,
		distManager: newDistManager(store),
	}
	return f
}

// update runs one update cycle and returns the bundles it imported.
func (f *bundleUpdateFixture) update() []string {
	f.t.Helper()
	f.imported = nil
	require.NoError(f.t, f.updater.Update(test.Logging(f.t)))
	return f.imported
}

// assertTable checks the update time of every bundle in the table.
func (f *bundleUpdateFixture) assertTable(want map[string]time.Time) {
	f.t.Helper()
	require.Len(f.t, f.table, len(want))
	for bundle, wantTime := range want {
		gotTime, ok := f.table[bundle]
		require.Truef(f.t, ok, "bundle %s is not in the table", bundle)
		assert.Truef(f.t, wantTime.Equal(gotTime), "bundle %s: want update time %s, got %s", bundle, wantTime, gotTime)
	}
}

// After the matcher migration resets all update times to the epoch, the next
// update must import every bundle once and record each bundle's own time (its
// entry mtime), not the time of the zip they came in.
func TestMultiBundleUpdate_ReimportsAfterTimestampReset(t *testing.T) {
	const (
		staleBundle = "nvd.json.zst"      // Has not been refreshed for a week.
		freshBundle = "rhel-vex.json.zst" // Refreshed an hour before the zip was built.
	)

	// Given a zip with sources of very different ages...
	f := newBundleUpdateFixture(t, []bundleZipEntry{
		{name: staleBundle, age: 7 * 24 * time.Hour},
		{name: freshBundle, age: time.Hour},
	})
	// ...and the table as left by the reset migration: all bundles at the epoch.
	epoch := time.Unix(0, 0).UTC()
	f.table[staleBundle] = epoch
	f.table[freshBundle] = epoch

	// Step 1: the first update imports both bundles. Even the week-old one is
	// newer than the epoch, so it is imported and gets its row corrected.
	assert.ElementsMatch(t, []string{staleBundle, freshBundle}, f.update())

	// Step 2: each bundle now records its own entry time. The stale bundle must
	// report a week-old time, not the (recent) time of the zip.
	wantTable := map[string]time.Time{
		staleBundle: f.entryTimes[staleBundle],
		freshBundle: f.entryTimes[freshBundle],
	}
	f.assertTable(wantTable)

	// Step 3: a second update with the same zip imports nothing and changes
	// nothing. The zip is downloaded again, because the aggregate (the oldest
	// bundle) is a week old and so predates the zip, but each bundle is
	// skipped on its own since its stored time equals its entry time.
	assert.Empty(t, f.update())
	f.assertTable(wantTable)
}

// A bundle whose stored update time is newer than its entry in the zip must be
// skipped, so an older snapshot (e.g. an offline bundle served by Central after
// newer data was already loaded) cannot roll the vulnerability data or its
// reported update time back. Only the equal-time case of this skip was covered
// before; this adds the strictly-newer case.
func TestMultiBundleUpdate_OlderBundleNotReimported(t *testing.T) {
	const (
		freshBundle     = "alpine.json.zst"
		protectedBundle = "nvd.json.zst" // carries a day-old snapshot in the zip
	)

	// A zip whose nvd entry is a day old, e.g. an older offline bundle.
	f := newBundleUpdateFixture(t, []bundleZipEntry{
		{name: freshBundle, age: time.Hour},
		{name: protectedBundle, age: 24 * time.Hour},
	})
	// alpine: stored just before its entry time, so it is imported normally.
	f.table[freshBundle] = f.entryTimes[freshBundle].Add(-time.Minute)
	// nvd: stored after its entry time, e.g. newer data was loaded before the
	// older bundle started being served.
	f.table[protectedBundle] = f.entryTimes[protectedBundle].Add(2 * time.Hour)

	// The stale nvd snapshot must not be imported: only alpine is.
	assert.Equal(t, []string{freshBundle}, f.update())

	// alpine advanced to its entry time; nvd kept the newer stored time.
	f.assertTable(map[string]time.Time{
		freshBundle:     f.entryTimes[freshBundle],
		protectedBundle: f.entryTimes[protectedBundle].Add(2 * time.Hour),
	})
}

func TestFetch(t *testing.T) {
	srv, now := testHTTPServer(t, func(_ *http.Request) io.ReadSeeker {
		return strings.NewReader("test")
	})

	u := &Updater{
		client:     srv.Client(),
		urls:       []string{srv.URL},
		root:       t.TempDir(),
		retryDelay: 1 * time.Second,
		retryMax:   1,
	}

	// Fetch file, as it's modified after the given time.
	f, timestamp, err := u.fetch(test.Logging(t), time.Time{})
	require.NoError(t, err)
	assert.NotNil(t, f)
	assert.Equal(t, now, timestamp)

	// Fetch file, as it's modified after the given time.
	f, timestamp, err = u.fetch(test.Logging(t), now.Add(-time.Minute))
	require.NoError(t, err)
	assert.NotNil(t, f)
	assert.Equal(t, now, timestamp)

	// Do not fetch file, as it's not modified after the given time.
	f, timestamp, err = u.fetch(test.Logging(t), now.Add(time.Minute))
	require.NoError(t, err)
	assert.Nil(t, f)
	assert.Equal(t, time.Time{}, timestamp)
}

func TestFetchRCBundle(t *testing.T) {
	var paths []string
	now, err := http.ParseTime(time.Now().UTC().Format(http.TimeFormat))
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/v1-rc/vulnerabilities.zip" {
			http.ServeContent(w, r, "test-file", now, strings.NewReader("rc"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	u := &Updater{
		client:     srv.Client(),
		urls:       []string{srv.URL + "/v1-rc/vulnerabilities.zip", srv.URL + "/v1/vulnerabilities.zip"},
		root:       t.TempDir(),
		retryDelay: 1 * time.Second,
		retryMax:   1,
	}

	f, timestamp, err := u.fetch(test.Logging(t), time.Time{})
	require.NoError(t, err)
	assert.NotNil(t, f)
	assert.Equal(t, now, timestamp)
	assert.Equal(t, []string{"/v1-rc/vulnerabilities.zip"}, paths)
}

func TestFetchRCBundleFallback(t *testing.T) {
	var paths []string
	now, err := http.ParseTime(time.Now().UTC().Format(http.TimeFormat))
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v1-rc/vulnerabilities.zip":
			http.NotFound(w, r)
		case "/v1/vulnerabilities.zip":
			http.ServeContent(w, r, "test-file", now, strings.NewReader("ga"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	u := &Updater{
		client:     srv.Client(),
		urls:       []string{srv.URL + "/v1-rc/vulnerabilities.zip", srv.URL + "/v1/vulnerabilities.zip"},
		root:       t.TempDir(),
		retryDelay: 1 * time.Second,
		retryMax:   1,
	}

	f, timestamp, err := u.fetch(test.Logging(t), time.Time{})
	require.NoError(t, err)
	assert.NotNil(t, f)
	assert.Equal(t, now, timestamp)
	assert.Equal(t, []string{"/v1-rc/vulnerabilities.zip", "/v1/vulnerabilities.zip"}, paths)
}

func TestUpdater_Initialized(t *testing.T) {
	t.Run("when initialized then return ready", func(t *testing.T) {
		ctx := test.Logging(t)
		ctrl := gomock.NewController(t)
		metaMock := mocks.NewMockMatcherMetadataStore(ctrl)
		u := Updater{
			metadataStore: metaMock,
		}
		u.initialized.Store(true)
		got := u.Initialized(ctx)
		assert.True(t, got, `expecting "ready" got "not ready"`)
	})

	t.Run("when not initialized and get last update is empty then return not ready", func(t *testing.T) {
		ctx := test.Logging(t)
		ctrl := gomock.NewController(t)
		metaMock := mocks.NewMockMatcherMetadataStore(ctrl)
		metaMock.
			EXPECT().
			GetLastVulnerabilityUpdate(gomock.Any())
		u := Updater{
			metadataStore: metaMock,
		}
		got := u.Initialized(ctx)
		assert.False(t, got, `expecting "not ready" got "ready"`)
	})

	t.Run("when not initialized and get last update is not empty then return ready", func(t *testing.T) {
		ctx := test.Logging(t)
		ctrl := gomock.NewController(t)
		metaMock := mocks.NewMockMatcherMetadataStore(ctrl)
		metaMock.
			EXPECT().
			GetLastVulnerabilityUpdate(gomock.Any()).
			Return(time.Now(), nil) // Non-zero
		u := Updater{
			metadataStore: metaMock,
		}
		got := u.Initialized(ctx)
		assert.True(t, got, `expecting "ready" got "not ready"`)
	})

	// The matcher migration that resets update timestamps to the epoch relies on
	// this to keep serving scans while bundles are re-imported.
	t.Run("when not initialized and get last update is the epoch then return ready", func(t *testing.T) {
		ctx := test.Logging(t)
		ctrl := gomock.NewController(t)
		metaMock := mocks.NewMockMatcherMetadataStore(ctrl)
		metaMock.
			EXPECT().
			GetLastVulnerabilityUpdate(gomock.Any()).
			Return(time.Unix(0, 0).UTC(), nil)
		u := Updater{
			metadataStore: metaMock,
		}
		got := u.Initialized(ctx)
		assert.True(t, got, `expecting "ready" got "not ready"`)
	})

	t.Run("when not initialized and get last update fails then log return not ready", func(t *testing.T) {
		var buf bytes.Buffer
		h := slog.NewJSONHandler(&buf, nil)
		prev := slog.Default()
		slog.SetDefault(slog.New(h))
		t.Cleanup(func() { slog.SetDefault(prev) })
		ctx := context.Background()
		ctrl := gomock.NewController(t)
		metaMock := mocks.NewMockMatcherMetadataStore(ctrl)
		metaMock.
			EXPECT().
			GetLastVulnerabilityUpdate(gomock.Any()).
			Return(time.Unix(0, 0), errors.New("last update failed (fake error)"))
		u := Updater{
			metadataStore: metaMock,
		}
		u.initialized.Store(false)
		got := u.Initialized(ctx)
		assert.False(t, got, `expecting "not ready" got "ready"`)

		var entry map[string]interface{}
		require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
		assert.Equal(t, "did not get previous vuln update timestamp", entry["msg"])
		assert.Contains(t, entry["reason"], "last update failed (fake error)")
		assert.Equal(t, "WARN", entry["level"])
	})
}

func TestIsBundleAllowed(t *testing.T) {
	tests := map[string]struct {
		allowlist set.FrozenSet[string]
		filename  string
		want      bool
	}{
		"empty allowlist permits all": {
			filename: "alpine.json.zst",
			want:     true,
		},
		"allowed bundle is permitted": {
			allowlist: set.NewFrozenSet("alpine", "nvd"),
			filename:  "alpine.json.zst",
			want:      true,
		},
		"non-allowed bundle is denied": {
			allowlist: set.NewFrozenSet("alpine", "nvd"),
			filename:  "ubuntu.json.zst",
			want:      false,
		},
		"directory prefix is ignored": {
			allowlist: set.NewFrozenSet("alpine", "nvd"),
			filename:  "bundles/alpine.json.zst",
			want:      true,
		},
		"directory prefix with non-allowed bundle is denied": {
			allowlist: set.NewFrozenSet("alpine", "nvd"),
			filename:  "bundles/ubuntu.json.zst",
			want:      false,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			u := &Updater{vulnBundleAllowlist: tc.allowlist}
			assert.Equal(t, tc.want, u.isBundleAllowed(tc.filename))
		})
	}
}

func TestRunMultiBundleUpdate_PartialFailure(t *testing.T) {
	bundleNames := []string{"alpine.json.zst", "nvd.json.zst", "rhel-vex.json.zst"}

	// Create a minimal valid zstd frame around empty content.
	makeZstd := func() []byte {
		var buf bytes.Buffer
		w, err := zstd.NewWriter(&buf)
		require.NoError(t, err)
		require.NoError(t, w.Close())
		return buf.Bytes()
	}

	entryModified, err := http.ParseTime(time.Now().Add(-2 * time.Hour).UTC().Format(http.TimeFormat))
	require.NoError(t, err)

	srv, now := testHTTPServer(t, func(_ *http.Request) io.ReadSeeker {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, name := range bundleNames {
			f, err := zw.CreateHeader(&zip.FileHeader{
				Name:     name,
				Method:   zip.Deflate,
				Modified: entryModified,
			})
			require.NoError(t, err)
			_, err = f.Write(makeZstd())
			require.NoError(t, err)
		}
		require.NoError(t, zw.Close())
		return bytes.NewReader(buf.Bytes())
	})

	ctrl := gomock.NewController(t)
	store := mocks.NewMockMatcherStore(ctrl)
	metadataStore := mocks.NewMockMatcherMetadataStore(ctrl)

	prevTime := entryModified.Add(-time.Minute)

	// importFunc fails for the second call (nvd), succeeds for the others.
	importCallCount := 0
	u := &Updater{
		locker:        &testLocker{locker: updates.NewLocalLockSource()},
		store:         store,
		metadataStore: metadataStore,
		client:        srv.Client(),
		urls:          []string{srv.URL},
		root:          t.TempDir(),
		skipGC:        true,
		importFunc: func(_ context.Context, _ io.Reader) error {
			importCallCount++
			if importCallCount == 2 {
				return errors.New("fake import error")
			}
			return nil
		},
		retryDelay:  1 * time.Second,
		retryMax:    1,
		distManager: newDistManager(store),
	}

	// Start of runMultiBundleUpdate.
	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(prevTime, nil)

	// Pre-registration phase: one call per bundle.
	preReg := make([]*gomock.Call, len(bundleNames))
	for i, name := range bundleNames {
		preReg[i] = metadataStore.EXPECT().
			GetOrSetLastVulnerabilityUpdate(gomock.Any(), name, prevTime).
			Return(prevTime, nil)
	}

	// Processing phase: return prevTime so each bundle proceeds to import.
	for _, name := range bundleNames {
		call := metadataStore.EXPECT().
			GetOrSetLastVulnerabilityUpdate(gomock.Any(), name, prevTime).
			Return(prevTime, nil)
		for _, pre := range preReg {
			call.After(pre)
		}
	}

	// SetLastVulnerabilityUpdate is called only for the two bundles that succeed.
	metadataStore.EXPECT().
		SetLastVulnerabilityUpdate(gomock.Any(), "alpine.json.zst", gomock.Cond(func(got time.Time) bool {
			return got.Equal(entryModified)
		})).
		Return(nil)
	metadataStore.EXPECT().
		SetLastVulnerabilityUpdate(gomock.Any(), "rhel-vex.json.zst", gomock.Cond(func(got time.Time) bool {
			return got.Equal(entryModified)
		})).
		Return(nil)

	// GC and distribution update run because at least one bundle succeeded.
	metadataStore.EXPECT().
		GCVulnerabilityUpdates(gomock.Any(), gomock.Any(), now).
		Return(nil)
	store.EXPECT().
		Distributions(gomock.Any()).
		Return(nil, nil)

	// Initialized check at end of runMultiBundleUpdate.
	metadataStore.EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(now, nil)

	err = u.Update(test.Logging(t))
	assert.ErrorContains(t, err, "nvd.json.zst")
	assert.Equal(t, 3, importCallCount, "all three bundles must be attempted")
}

func TestIsRetryableDialError(t *testing.T) {
	testCases := map[string]struct {
		err  error
		want bool
	}{
		"nil": {
			err:  nil,
			want: false,
		},
		"non-OpError": {
			err:  errors.New("connection refused"),
			want: false,
		},
		"read op": {
			err:  &net.OpError{Op: "read", Err: errors.New("connection refused")},
			want: false,
		},
		"connection refused": {
			err:  &net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}},
			want: true,
		},
		"i/o timeout": {
			err:  &net.OpError{Op: "dial", Err: &net.DNSError{IsTimeout: true}},
			want: true,
		},
		"other dial error": {
			err:  &net.OpError{Op: "dial", Err: errors.New("no route to host")},
			want: false,
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, isRetryableDialError(tc.err))
		})
	}
}

func TestUpdater_Import(t *testing.T) {
	ctx := test.Logging(t)
	ctrl := gomock.NewController(t)

	// Represents one vulnerability or enrichment iteration.
	type iteration struct {
		O   *driver.UpdateOperation
		V   []*claircore.Vulnerability
		E   []*driver.EnrichmentRecord
		Err string // Set to fail the iteration.
	}

	// Mock jsonblob.Iterate with fake iterations. Operations, vulnerabilities and
	// enrichments are yielded in order. If Err is set, yields the operation followed
	// by an error, unless the operation is nil, then yields error immediately.
	mockIterate := func(t *testing.T, ops ...*iteration) func(_ io.Reader) (jsonblob.OperationIter, func() error) {
		var err error
		return func(_ io.Reader) (jsonblob.OperationIter, func() error) {
			opIt := func(yield func(*driver.UpdateOperation, jsonblob.RecordIter) bool) {
				for _, o := range ops {
					if o.O == nil && o.Err != "" {
						err = errors.New(o.Err)
						break
					}
					ok := yield(o.O, func(yield func(*claircore.Vulnerability, *driver.EnrichmentRecord) bool) {
						if o.Err != "" {
							err = errors.New(o.Err)
							return
						}
						for _, v := range o.V {
							if !yield(v, nil) {
								break
							}
						}
						for _, e := range o.E {
							if !yield(nil, e) {
								break
							}
						}
					})
					if !ok {
						break
					}
				}
			}
			itErr := func() error {
				return err
			}
			return opIt, itErr
		}
	}

	t.Run("when operation exists then skip updates", func(t *testing.T) {
		// First operation, no records. Second, with records.
		want := []*iteration{
			{
				O: &driver.UpdateOperation{
					Kind:        driver.VulnerabilityKind,
					Updater:     "fake-updater",
					Fingerprint: "fake-fingerprint",
				},
			},
			{
				O: &driver.UpdateOperation{
					Kind:        driver.VulnerabilityKind,
					Updater:     "another-fake-updater",
					Fingerprint: "another-fake-fingerprint",
				},
				V: test.GenUniqueVulnerabilities(5, "another-fake-updater"),
			},
		}

		// Database already has the same operation.
		storeMock := mocks.NewMockMatcherStore(ctrl)
		var gotVulns []*claircore.Vulnerability
		gomock.InOrder(
			storeMock.
				EXPECT().
				GetUpdateOperations(gomock.Any(), driver.VulnerabilityKind, "fake-updater").
				Return(map[string][]driver.UpdateOperation{"fake-updater": {
					driver.UpdateOperation{Fingerprint: "fake-fingerprint"},
				}}, nil),
			storeMock.
				EXPECT().
				GetUpdateOperations(gomock.Any(), driver.VulnerabilityKind, "another-fake-updater").
				Return(map[string][]driver.UpdateOperation{"another-fake-updater": {}}, nil),
			storeMock.
				EXPECT().
				UpdateVulnerabilitiesIter(gomock.Any(), "another-fake-updater", driver.Fingerprint("another-fake-fingerprint"), gomock.Any()).
				Do(func(_, _, _ any, it datastore.VulnerabilityIter) {
					it(func(v *claircore.Vulnerability, err error) bool {
						assert.NoError(t, err)
						gotVulns = append(gotVulns, v)
						return true
					})
				}),
		)

		u := &Updater{store: storeMock}
		u.iterateFunc = mockIterate(t, want...)

		err := u.Import(ctx, nil)

		assert.NoError(t, err)
		if !cmp.Equal(gotVulns, want[1].V) {
			t.Error(cmp.Diff(gotVulns, want[1].V))
		}
	})

	t.Run("when new vuln and enrichment operations then update", func(t *testing.T) {
		// One operation, one vulnerability.
		const vulnUpdater = "fake-vuln-updater"
		const vulnFingerprint = "fake-vuln-fingerprint"

		const enrichUpdater = "fake-enrich-updater"
		const enrichFingerprint = "fake-enrich-fingerprint"

		var want, got []*iteration

		want = append(want,
			&iteration{
				O: &driver.UpdateOperation{
					Kind:        driver.VulnerabilityKind,
					Updater:     vulnUpdater,
					Fingerprint: vulnFingerprint,
				},
				V: test.GenUniqueVulnerabilities(10, vulnUpdater),
			},
			&iteration{
				O: &driver.UpdateOperation{
					Kind:        driver.EnrichmentKind,
					Updater:     enrichUpdater,
					Fingerprint: enrichFingerprint,
				},
				E: func() (ens []*driver.EnrichmentRecord) {
					for _, e := range test.GenEnrichments(15) {
						ep := e
						ens = append(ens, &ep)
					}
					return
				}(),
			})

		storeMock := mocks.NewMockMatcherStore(ctrl)
		for i := range want {
			got = append(got, &iteration{})
			wantIter := want[i]
			gotIter := got[i]
			opCall := storeMock.
				EXPECT().
				GetUpdateOperations(gomock.Any(), wantIter.O.Kind, wantIter.O.Updater).
				Return(map[string][]driver.UpdateOperation{wantIter.O.Updater: {}}, nil).
				Do(func(_ any, kind driver.UpdateKind, updater string) {
					gotIter.O = &driver.UpdateOperation{
						Kind:        kind,
						Updater:     updater,
						Fingerprint: wantIter.O.Fingerprint,
					}
				})
			switch wantIter.O.Kind {
			case driver.VulnerabilityKind:
				storeMock.
					EXPECT().
					UpdateVulnerabilitiesIter(gomock.Any(), wantIter.O.Updater, wantIter.O.Fingerprint, gomock.Any()).
					Do(func(_, _, _ any, it datastore.VulnerabilityIter) {
						it(func(v *claircore.Vulnerability, err error) bool {
							assert.NoError(t, err)
							gotIter.V = append(gotIter.V, v)
							return true
						})
					}).
					After(opCall)
			case driver.EnrichmentKind:
				storeMock.
					EXPECT().
					UpdateEnrichmentsIter(gomock.Any(), wantIter.O.Updater, wantIter.O.Fingerprint, gomock.Any()).
					Do(func(_, _, _ any, it datastore.EnrichmentIter) {
						it(func(e *driver.EnrichmentRecord, err error) bool {
							assert.NoError(t, err)
							gotIter.E = append(gotIter.E, e)
							return true
						})
					}).
					After(opCall)
			}
		}

		u := &Updater{store: storeMock}
		u.iterateFunc = mockIterate(t, want...)
		err := u.Import(ctx, nil)

		assert.NoError(t, err)
		if !cmp.Equal(got, want) {
			t.Error(cmp.Diff(got, want))
		}
	})

	t.Run("when iteration fails then stop and return the error", func(t *testing.T) {
		var want, got []*iteration

		want = append(want,
			&iteration{
				O: &driver.UpdateOperation{
					Kind:        driver.VulnerabilityKind,
					Updater:     "fake-updater",
					Fingerprint: "fake-updater-fingerprint",
				},
				V: test.GenUniqueVulnerabilities(10, "fake-updater"),
			},
			&iteration{
				O: &driver.UpdateOperation{
					Kind:        driver.VulnerabilityKind,
					Updater:     "another-fake-updater",
					Fingerprint: "fake-updater-fingerprint",
				},
				Err: "fake error in the iteration",
			})

		storeMock := mocks.NewMockMatcherStore(ctrl)
		got = append(got, &iteration{}, &iteration{})

		gomock.InOrder(
			// First iteration.
			storeMock.
				EXPECT().
				GetUpdateOperations(gomock.Any(), want[0].O.Kind, want[0].O.Updater).
				Return(map[string][]driver.UpdateOperation{want[0].O.Updater: {}}, nil).
				Do(func(_ any, kind driver.UpdateKind, updater string) {
					got[0].O = &driver.UpdateOperation{
						Kind:        kind,
						Updater:     updater,
						Fingerprint: want[0].O.Fingerprint,
					}
				}),
			storeMock.
				EXPECT().
				UpdateVulnerabilitiesIter(gomock.Any(), want[0].O.Updater, want[0].O.Fingerprint, gomock.Any()).
				Do(func(_, _, _ any, it datastore.VulnerabilityIter) {
					it(func(v *claircore.Vulnerability, err error) bool {
						assert.NoError(t, err)
						got[0].V = append(got[0].V, v)
						return true
					})
				}),

			// Second iteration.
			storeMock.
				EXPECT().
				GetUpdateOperations(gomock.Any(), want[1].O.Kind, want[1].O.Updater).
				Return(map[string][]driver.UpdateOperation{want[1].O.Updater: {}}, nil).
				Do(func(_ any, kind driver.UpdateKind, updater string) {
					got[1].O = &driver.UpdateOperation{
						Kind:        kind,
						Updater:     updater,
						Fingerprint: want[1].O.Fingerprint,
					}
				}),
			storeMock.
				EXPECT().
				UpdateVulnerabilitiesIter(gomock.Any(), want[1].O.Updater, want[1].O.Fingerprint, gomock.Any()).
				DoAndReturn(func(_, _, _ any, it datastore.VulnerabilityIter) (any, error) {
					var iterErr error
					it(func(v *claircore.Vulnerability, err error) bool {
						assert.Error(t, err, "fake error")
						got[1].Err = err.Error()
						iterErr = fmt.Errorf("iterating on vulnerabilities: %w", err)
						return false
					})
					return nil, iterErr
				}),
		)

		u := &Updater{store: storeMock}
		u.iterateFunc = mockIterate(t, want...)
		err := u.Import(ctx, nil)

		assert.Error(t, err, "iterating on vulnerabilities: fake error")
		if !cmp.Equal(got, want) {
			t.Error(cmp.Diff(got, want))
		}
	})
}
