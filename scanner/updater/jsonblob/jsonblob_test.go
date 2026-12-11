package jsonblob

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/bytedance/sonic"
	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
	"github.com/quay/claircore"
	"github.com/quay/claircore/libvuln/driver"
)

const frozenRHELVEXSHA256 = "3affcf385f1f60374bb91888a5be23ead39f688e4ddea119be1b3b691cc750c9"
const frozenRHELVEXDigest = "ef49aabe7ff56d9819fd29e3218c8670991620981c74818df43589f0930d8610"

type observedRecord struct {
	vulnerability string
	enrichment    bool
}

type observedOperation struct {
	ref     uuid.UUID
	updater string
	kind    string
	records []observedRecord
}

func consumeAll(t *testing.T, input io.Reader) ([]observedOperation, error) {
	t.Helper()
	iter, errFn := Iterate(input)
	var got []observedOperation
	for op, records := range iter {
		seen := observedOperation{ref: op.Ref, updater: op.Updater, kind: string(op.Kind)}
		for vuln, enrichment := range records {
			record := observedRecord{enrichment: enrichment != nil}
			if vuln != nil {
				record.vulnerability = vuln.Name
			}
			seen.records = append(seen.records, record)
		}
		got = append(got, seen)
	}
	return got, errFn()
}

func TestIterateDecodesGroupedVulnerabilitiesAndEnrichment(t *testing.T) {
	const ref1 = "00000000-0000-4000-8000-000000000011"
	const ref2 = "00000000-0000-4000-8000-000000000012"
	input := strings.Join([]string{
		`{"Ref":"` + ref1 + `","Updater":"rhel-vex","Fingerprint":"fp1","Date":"2026-12-11T12:34:56Z","Kind":"vulnerability","Vuln":{"id":"CVE-1","name":"CVE-1","package":{"name":"pkg","source":{"name":"src"}},"Self":{"space":"nvd","name":"CVE-1"},"Aliases":[{"space":"ghsa","name":"GHSA-1"}],"unknown":{"ignored":true}},"Enrichment":{"Tags":["must-not-be-returned"]}}`,
		`{"Ref":"` + ref1 + `","Updater":"rhel-vex","Fingerprint":"fp1","Date":"2026-12-11T12:34:56Z","Kind":"vulnerability","Vuln":{"id":"CVE-2","name":"CVE-2"}}`,
		`{"Ref":"` + ref2 + `","Updater":"rhel-enrichment","Fingerprint":"fp2","Date":"2026-12-11T12:34:56Z","Kind":"enrichment","Enrichment":{"Tags":["CVE-1"],"Enrichment":{"score":7}},"Vuln":{"id":"must-not-be-returned"}}`,
	}, "\n")

	got, err := consumeAll(t, strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ref.String() != ref1 || got[0].updater != "rhel-vex" || got[0].kind != "vulnerability" || len(got[0].records) != 2 || got[0].records[0].vulnerability != "CVE-1" || got[0].records[0].enrichment || got[0].records[1].vulnerability != "CVE-2" {
		t.Fatalf("unexpected vulnerability operations: %+v", got)
	}
	if got[1].ref.String() != ref2 || got[1].updater != "rhel-enrichment" || got[1].kind != "enrichment" || len(got[1].records) != 1 || !got[1].records[0].enrichment {
		t.Fatalf("unexpected enrichment operation: %+v", got[1])
	}
}

func TestIterateSkipDrainsGroupAndContinues(t *testing.T) {
	const skippedRef = "00000000-0000-4000-8000-000000000021"
	const wantedRef = "00000000-0000-4000-8000-000000000022"
	input := fmt.Sprintf(
		`{"Ref":%q,"Updater":"skip","Fingerprint":"fp","Date":"2026-12-11T12:34:56Z","Kind":"vulnerability","Vuln":{"id":"ignored"}}`+"\n"+
			`{"Ref":%q,"Updater":"skip","Fingerprint":"fp","Date":"2026-12-11T12:34:56Z","Kind":"vulnerability","Vuln":"wrong type"}`+"\n"+
			`{"Ref":%q,"Updater":"keep","Fingerprint":"fp","Date":"2026-12-11T12:34:56Z","Kind":"vulnerability","Vuln":{"id":"kept","name":"CVE-kept"}}`,
		skippedRef, skippedRef, wantedRef)
	iter, errFn := Iterate(strings.NewReader(input))
	var got []observedOperation
	for op, records := range iter {
		if op.Updater == "skip" {
			continue
		}
		seen := observedOperation{ref: op.Ref, updater: op.Updater, kind: string(op.Kind)}
		for vuln, enrichment := range records {
			seen.records = append(seen.records, observedRecord{vulnerability: vuln.Name, enrichment: enrichment != nil})
		}
		got = append(got, seen)
	}
	if err := errFn(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ref.String() != wantedRef || got[0].updater != "keep" || len(got[0].records) != 1 || got[0].records[0].vulnerability != "CVE-kept" {
		t.Fatalf("unexpected operations after skipped group: %+v", got)
	}
}

func TestIterateRetainsOmittedDiskEntryFields(t *testing.T) {
	const ref = "00000000-0000-4000-8000-000000000031"
	input := fmt.Sprintf(
		`{"Ref":%q,"Updater":"rhel-vex","Fingerprint":"fp","Date":"2026-12-11T12:34:56Z","Kind":"vulnerability","Vuln":{"id":"first","name":"first"}}`+"\n"+
			`{}`, ref)
	got, err := consumeAll(t, strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ref.String() != ref || got[0].updater != "rhel-vex" || len(got[0].records) != 2 || got[0].records[1].vulnerability != "first" {
		t.Fatalf("omitted metadata was not retained: %+v", got)
	}
}

func TestIterateFramesLargeMultilineAndAdjacentRecords(t *testing.T) {
	const ref1 = "00000000-0000-4000-8000-000000000041"
	const ref2 = "00000000-0000-4000-8000-000000000042"
	large := strings.Repeat("x", 70*1024)
	first := fmt.Sprintf(`{"Ref":%q,"Updater":"one","Fingerprint":"fp","Date":"2026-12-11T12:34:56Z","Kind":"vulnerability","Vuln":{"id":"large","name":%q}}`, ref1, large)
	var pretty bytes.Buffer
	if err := jsonIndent(&pretty, []byte(first)); err != nil {
		t.Fatal(err)
	}
	second := fmt.Sprintf(`{"Ref":%q,"Updater":"two","Fingerprint":"fp","Date":"2026-12-11T12:34:56Z","Kind":"vulnerability","Vuln":{"id":"next","name":"next"}}`, ref2)
	got, err := consumeAll(t, bytes.NewReader(append(pretty.Bytes(), []byte(second)...)))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].records[0].vulnerability != large || got[1].records[0].vulnerability != "next" {
		t.Fatalf("large/multiline/adjacent input was not preserved: operations=%d", len(got))
	}
}

func TestIteratePropagatesReaderAndPayloadErrors(t *testing.T) {
	const ref = "00000000-0000-4000-8000-000000000051"
	readerErr := errors.New("fixture read failure")
	input := fmt.Sprintf(`{"Ref":%q,"Updater":"rhel-vex","Fingerprint":"fp","Date":"2026-12-11T12:34:56Z","Kind":"vulnerability","Vuln":{"id":"x"}}`, ref)
	_, err := consumeAll(t, &errorAfterBytes{data: []byte(input), err: readerErr})
	if !errors.Is(err, readerErr) {
		t.Fatalf("reader error = %v, want %v", err, readerErr)
	}

	for _, payload := range []string{"", `,"Vuln":null`} {
		missing := fmt.Sprintf(`{"Ref":%q,"Kind":"vulnerability"%s}`, ref, payload)
		_, err = consumeAll(t, strings.NewReader(missing))
		if err == nil || !strings.Contains(err.Error(), "missing vulnerability payload") {
			t.Errorf("missing selected payload (%s) error = %v", payload, err)
		}
	}
}

func TestIterateFrozenRHELVEXDigest(t *testing.T) {
	path := os.Getenv("ROX_JSONBLOB_RHEL_VEX_ZST")
	if path == "" {
		t.Skip("set ROX_JSONBLOB_RHEL_VEX_ZST to run the frozen-feed digest")
	}
	compressed, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	fileHash := sha256.New()
	if _, err := io.Copy(fileHash, compressed); err != nil {
		compressed.Close()
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", fileHash.Sum(nil)); got != frozenRHELVEXSHA256 {
		t.Fatalf("frozen input SHA256 = %s, want %s", got, frozenRHELVEXSHA256)
	}

	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder, err := zstd.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.Close()
	h := sha256.New()
	operations, records := 0, 0
	iter, errFn := Iterate(decoder)
	for op, recordIter := range iter {
		operations++
		if err := appendDigest(h, 'o', op); err != nil {
			t.Fatal(err)
		}
		for vuln, enrichment := range recordIter {
			records++
			if vuln == nil && enrichment == nil {
				_, _ = h.Write([]byte{'n'})
				continue
			}
			if vuln != nil {
				if err := appendDigest(h, 'v', vuln); err != nil {
					t.Fatal(err)
				}
			}
			if enrichment != nil {
				if err := appendDigest(h, 'e', enrichment); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := errFn(); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); operations != 1 || records != 5_008_076 || got != frozenRHELVEXDigest {
		t.Fatalf("frozen digest: operations=%d records=%d sha256=%s", operations, records, got)
	}
}

func TestIterateFrozenRHELVEXSkipConsumesAllRecords(t *testing.T) {
	path := os.Getenv("ROX_JSONBLOB_RHEL_VEX_ZST")
	if path == "" {
		t.Skip("set ROX_JSONBLOB_RHEL_VEX_ZST to run the frozen-feed skip check")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder, err := zstd.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.Close()
	operations := 0
	iter, errFn := Iterate(decoder)
	for range iter {
		operations++
		// Do not consume the nested iterator; Iterate must drain the operation.
	}
	if err := errFn(); err != nil {
		t.Fatal(err)
	}
	if operations != 1 {
		t.Fatalf("skipped operations = %d, want 1", operations)
	}
}

func appendDigest(h hash.Hash, marker byte, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, _ = h.Write([]byte{marker})
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(data)))
	_, _ = h.Write(size[:])
	_, _ = h.Write(data)
	return nil
}

func BenchmarkRHELVEXFraming50k(b *testing.B) {
	path := os.Getenv("ROX_JSONBLOB_RHEL_VEX_ZST")
	if path == "" {
		b.Skip("set ROX_JSONBLOB_RHEL_VEX_ZST to run the framing benchmark")
	}
	input, err := firstRecords(path, 50_000)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(input)))
	for _, tc := range []struct {
		name string
		iter func(io.Reader) (OperationIter, func() error)
	}{
		{name: "standard", iter: Iterate},
		{name: "line", iter: iterateLineFramed},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				iter, errFn := tc.iter(bytes.NewReader(input))
				for _, records := range iter {
					for range records {
					}
				}
				if err := errFn(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func firstRecords(path string, count int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	decoder, err := zstd.NewReader(file)
	if err != nil {
		return nil, err
	}
	defer decoder.Close()
	r := bufio.NewReaderSize(decoder, 256*1024)
	input := make([]byte, 0, 16*1024*1024)
	for i := 0; i < count; i++ {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return nil, fmt.Errorf("read record %d: %w", i+1, err)
		}
		input = append(input, line...)
	}
	return input, nil
}

// iterateLineFramed exists only for the benchmark; production framing remains
// json.Decoder so multiline and adjacent JSON values keep their existing behavior.
func iterateLineFramed(r io.Reader) (OperationIter, func() error) {
	var err error
	var de diskEntry
	reader := bufio.NewReaderSize(r, 256*1024)
	var eof bool
	read := func() {
		if eof {
			err = io.EOF
			return
		}
		var line []byte
		for {
			part, readErr := reader.ReadSlice('\n')
			line = append(line, part...)
			if readErr == bufio.ErrBufferFull {
				continue
			}
			if readErr != nil && readErr != io.EOF {
				err = readErr
				return
			}
			if readErr == io.EOF {
				eof = true
			}
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				if eof {
					err = io.EOF
				}
				return
			}
			err = sonic.ConfigStd.Unmarshal(line, &de)
			return
		}
	}
	read()
	iter := func(yield func(*driver.UpdateOperation, RecordIter) bool) {
		for err == nil {
			op := &driver.UpdateOperation{Ref: de.Ref, Updater: de.Updater, Fingerprint: de.Fingerprint, Date: de.Date, Kind: de.Kind}
			records := func(yield func(*claircore.Vulnerability, *driver.EnrichmentRecord) bool) {
				for err == nil && op.Ref == de.Ref {
					vuln, enrichment, unmarshalErr := de.Unmarshal()
					if unmarshalErr != nil || !yield(vuln, enrichment) {
						err = unmarshalErr
						return
					}
					read()
				}
			}
			if !yield(op, records) {
				return
			}
			for err == nil && op.Ref == de.Ref {
				read()
			}
		}
	}
	return iter, func() error {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
}

type errorAfterBytes struct {
	data []byte
	err  error
}

func (r *errorAfterBytes) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		return n, r.err
	}
	return n, nil
}

func jsonIndent(dst *bytes.Buffer, src []byte) error {
	return json.Indent(dst, src, "", "  ")
}
