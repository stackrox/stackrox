package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/quay/claircore"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/quay/claircore/libvuln/jsonblob"
	"github.com/stretchr/testify/require"
)

func TestArchiveWriterRoundTrip(t *testing.T) {
	ctx := t.Context()
	const vulnerabilityMember = "alpine.json.zst"
	const enrichmentMember = "nvd.json.zst"
	vulnerability := &claircore.Vulnerability{
		Name: "CVE-2026-0001", Package: &claircore.Package{Name: "example"}, FixedInVersion: "2.0",
	}
	enrichment := driver.EnrichmentRecord{
		Tags: []string{vulnerability.Name}, Enrichment: json.RawMessage(`{"id":"CVE-2026-0001","score":7.5}`),
	}
	vulnerabilities, err := jsonblob.New()
	require.NoError(t, err)
	_, err = vulnerabilities.UpdateVulnerabilities(ctx, "alpine", "source",
		[]*claircore.Vulnerability{vulnerability, {Name: "CVE-2026-0002", Package: &claircore.Package{Name: "example"}}})
	require.NoError(t, err)

	enrichments, err := jsonblob.New()
	require.NoError(t, err)
	_, err = enrichments.UpdateEnrichments(ctx, "nvd", "source", []driver.EnrichmentRecord{enrichment})
	require.NoError(t, err)

	var vulnerabilityJSON, enrichmentJSON bytes.Buffer
	require.NoError(t, vulnerabilities.Store(&vulnerabilityJSON))
	require.NoError(t, enrichments.Store(&enrichmentJSON))
	input := buildSourceArchive(t, []testArchiveMember{
		{Name: enrichmentMember, Records: enrichmentJSON.Bytes()},
		{Name: "bundles/" + vulnerabilityMember, Records: vulnerabilityJSON.Bytes()},
	})
	members := []string{vulnerabilityMember, enrichmentMember}
	source, err := readSourceMembers(input, members)
	require.NoError(t, err)

	revision := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	build := func(revision time.Time) []byte {
		t.Helper()
		var archive bytes.Buffer
		var visited []string
		err := writeArchive(ctx, &archive, revision, members, func(name string, emit recordConsumer) error {
			visited = append(visited, name)
			return readMember(ctx, source[name], func(op *driver.UpdateOperation, v *claircore.Vulnerability, e *driver.EnrichmentRecord) error {
				if v != nil && v.Name != vulnerability.Name {
					return nil
				}
				return emit(op, v, e)
			})
		})
		require.NoError(t, err)
		require.Equal(t, members, visited)
		return archive.Bytes()
	}

	first := build(revision)
	require.Equal(t, first, build(revision))

	readFingerprints := func(archive []byte, revision time.Time) []driver.Fingerprint {
		t.Helper()
		reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		require.NoError(t, err)
		require.Len(t, reader.File, 2)
		var fingerprints []driver.Fingerprint
		for i, member := range reader.File {
			require.Equal(t, members[i], member.Name)
			require.True(t, revision.Equal(member.Modified))
			err := readMember(ctx, member, func(op *driver.UpdateOperation, v *claircore.Vulnerability, e *driver.EnrichmentRecord) error {
				require.True(t, revision.Equal(op.Date))
				require.NotEmpty(t, op.Ref)
				fingerprints = append(fingerprints, op.Fingerprint)
				if member.Name == vulnerabilityMember {
					require.Equal(t, vulnerability, v)
				} else {
					require.Equal(t, &enrichment, e)
				}
				return nil
			})
			require.NoError(t, err)
		}
		require.Len(t, fingerprints, 2)
		return fingerprints
	}

	nextRevision := revision.Add(2 * time.Second)
	original := readFingerprints(first, revision)
	republished := readFingerprints(build(nextRevision), nextRevision)
	require.NotEqual(t, original[0], republished[0])
	require.NotEqual(t, original[1], republished[1])
}

func TestArchiveWriterRejectsBadInput(t *testing.T) {
	const member = "osv.json.zst"
	input := buildSourceArchive(t, []testArchiveMember{{Name: member}, {Name: "bundles/" + member}})
	_, err := readSourceMembers(input, []string{member})
	require.ErrorContains(t, err, "ambiguous source member")
	_, err = readSourceMembers(input, []string{"nvd.json.zst"})
	require.ErrorContains(t, err, "missing source member")

	var records bytes.Buffer
	store, err := jsonblob.New()
	require.NoError(t, err)
	_, err = store.UpdateVulnerabilities(t.Context(), "osv", "source",
		[]*claircore.Vulnerability{{Name: "CVE-2026-0001", Package: &claircore.Package{Name: "example"}}})
	require.NoError(t, err)
	require.NoError(t, store.Store(&records))
	malformedRecords := append(records.Bytes(), `{"Kind":"vulnerability"}`...)
	input = buildSourceArchive(t, []testArchiveMember{{Name: member, Records: malformedRecords}})
	calls := 0
	err = readMember(t.Context(), input.File[0], func(*driver.UpdateOperation, *claircore.Vulnerability, *driver.EnrichmentRecord) error {
		calls++
		return nil
	})
	require.ErrorContains(t, err, "invalid importer record")
	require.Equal(t, 1, calls)
}

type testArchiveMember struct {
	Name    string
	Records []byte
}

func buildSourceArchive(t *testing.T, members []testArchiveMember) *zip.Reader {
	t.Helper()
	var output bytes.Buffer
	archive := zip.NewWriter(&output)
	for _, member := range members {
		w, err := archive.Create(member.Name)
		require.NoError(t, err)
		compressed, err := zstd.NewWriter(w, zstd.WithEncoderConcurrency(1))
		require.NoError(t, err)
		_, err = compressed.Write(member.Records)
		require.NoError(t, err)
		require.NoError(t, compressed.Close())
	}
	require.NoError(t, archive.Close())
	reader, err := zip.NewReader(bytes.NewReader(output.Bytes()), int64(output.Len()))
	require.NoError(t, err)
	return reader
}
