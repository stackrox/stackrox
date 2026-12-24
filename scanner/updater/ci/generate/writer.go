package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/quay/claircore"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/quay/claircore/libvuln/jsonblob"
	"github.com/stackrox/rox/pkg/utils"
	"github.com/stackrox/rox/pkg/uuid"
	importer "github.com/stackrox/rox/scanner/updater/jsonblob"
)

type recordConsumer = func(*driver.UpdateOperation, *claircore.Vulnerability, *driver.EnrichmentRecord) error

func readSourceMembers(source *zip.Reader, names []string) (map[string]*zip.File, error) {
	members := make(map[string]*zip.File, len(names))
	for _, name := range names {
		members[name] = nil
	}
	for _, file := range source.File {
		name := strings.TrimPrefix(file.Name, "bundles/")
		previous, wanted := members[name]
		if !wanted {
			continue
		}
		if previous != nil {
			return nil, fmt.Errorf("ambiguous source member %q", name)
		}
		members[name] = file
	}
	for _, name := range names {
		if members[name] == nil {
			return nil, fmt.Errorf("missing source member %q", name)
		}
	}
	return members, nil
}

func readMember(ctx context.Context, source *zip.File, consume recordConsumer) error {
	compressed, err := source.Open()
	if err != nil {
		return fmt.Errorf("open ZIP member %q: %w", source.Name, err)
	}
	defer utils.IgnoreError(compressed.Close)
	reader, err := zstd.NewReader(compressed, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return fmt.Errorf("create zstd reader for %q: %w", source.Name, err)
	}
	defer reader.Close()

	operations, readErr := importer.Iterate(&checkedRecords{decoder: json.NewDecoder(reader)})
	for operation, records := range operations {
		for vulnerability, enrichment := range records {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("read ZIP member %q: %w", source.Name, err)
			}
			if vulnerability == nil && enrichment == nil {
				return fmt.Errorf("unsupported update kind %q in %q", operation.Kind, source.Name)
			}
			if err := consume(operation, vulnerability, enrichment); err != nil {
				return err
			}
		}
	}
	if err := readErr(); err != nil {
		return fmt.Errorf("read ZIP member %q: %w", source.Name, err)
	}
	return nil
}

// checkedRecords verifies each envelope before the production reader decodes
// its payload. That reader reuses an envelope, so a missing field could
// otherwise inherit a value from the preceding record.
type checkedRecords struct {
	decoder  *json.Decoder
	previous driver.UpdateOperation
	pending  []byte
}

func (r *checkedRecords) Read(output []byte) (int, error) {
	if len(r.pending) == 0 {
		var record json.RawMessage
		if err := r.decoder.Decode(&record); err != nil {
			if errors.Is(err, io.EOF) {
				return 0, io.EOF
			}
			return 0, fmt.Errorf("decode importer record: %w", err)
		}
		if err := r.checkRecord(record); err != nil {
			return 0, err
		}
		r.pending = append(record, '\n')
	}
	read := copy(output, r.pending)
	r.pending = r.pending[read:]
	return read, nil
}

func (r *checkedRecords) checkRecord(record []byte) error {
	var envelope struct {
		driver.UpdateOperation
		Vuln *struct {
			Package *struct{ Name *string }
		}
		Enrichment *struct {
			Tags       []string
			Enrichment map[string]json.RawMessage
		}
	}
	if err := json.Unmarshal(record, &envelope); err != nil {
		return fmt.Errorf("invalid importer record: %w", err)
	}
	operation := envelope.UpdateOperation
	if operation.Ref == [16]byte{} || operation.Updater == "" || operation.Date.IsZero() || operation.Fingerprint == "" {
		return errors.New("invalid importer record: missing update operation metadata")
	}
	// The importer takes metadata from the first record of each contiguous Ref group.
	previous := r.previous
	if operation.Ref == previous.Ref &&
		(operation.Updater != previous.Updater || !operation.Date.Equal(previous.Date) ||
			operation.Fingerprint != previous.Fingerprint || operation.Kind != previous.Kind) {
		return fmt.Errorf("invalid importer record: conflicting metadata for operation %s", operation.Ref)
	}
	var validPayload bool
	switch envelope.Kind {
	case driver.VulnerabilityKind:
		vulnerability := envelope.Vuln
		validPayload = vulnerability != nil && vulnerability.Package != nil && vulnerability.Package.Name != nil
	case driver.EnrichmentKind:
		enrichment := envelope.Enrichment
		validPayload = enrichment != nil && (enrichment.Tags == nil) == (enrichment.Enrichment == nil)
	}
	if !validPayload {
		return errors.New("invalid importer record")
	}
	r.previous = operation
	return nil
}

func writeArchive(ctx context.Context, output io.Writer, revision time.Time, members []string, visit func(string, recordConsumer) error) error {
	archive := zip.NewWriter(output)
	for _, name := range members {
		header := &zip.FileHeader{Name: name, Method: zip.Store, Modified: revision.UTC()}
		header.SetMode(0o644)
		member, err := archive.CreateHeader(header)
		if err != nil {
			return fmt.Errorf("create ZIP member %q: %w", name, err)
		}
		compressed, err := zstd.NewWriter(member, zstd.WithEncoderConcurrency(1))
		if err != nil {
			return fmt.Errorf("create zstd writer for %q: %w", name, err)
		}
		err = writeMember(ctx, compressed, revision.UTC(), func(emit recordConsumer) error {
			return visit(name, emit)
		})
		if err := errors.Join(err, compressed.Close()); err != nil {
			return fmt.Errorf("writing %s: %w", name, err)
		}
	}
	if err := archive.Close(); err != nil {
		return fmt.Errorf("close output ZIP: %w", err)
	}
	return nil
}

type retainedOperation struct {
	metadata        *driver.UpdateOperation
	vulnerabilities []*claircore.Vulnerability
	enrichments     []driver.EnrichmentRecord
}

func writeMember(ctx context.Context, output io.Writer, revision time.Time, visit func(recordConsumer) error) error {
	encoder := json.NewEncoder(output)
	encoder.SetEscapeHTML(false)

	var current retainedOperation
	retain := func(operation *driver.UpdateOperation, vulnerability *claircore.Vulnerability, enrichment *driver.EnrichmentRecord) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("retain update record: %w", err)
		}
		if current.metadata == nil {
			current.metadata = operation
		} else if current.metadata.Ref != operation.Ref {
			if err := writeOperation(ctx, encoder, revision, current); err != nil {
				return err
			}
			current = retainedOperation{metadata: operation}
		}
		if vulnerability != nil {
			current.vulnerabilities = append(current.vulnerabilities, vulnerability)
		} else {
			current.enrichments = append(current.enrichments, *enrichment)
		}
		return nil
	}
	if err := visit(retain); err != nil {
		return err
	}
	if current.metadata == nil {
		return errors.New("required selection is empty")
	}
	return writeOperation(ctx, encoder, revision, current)
}

func writeOperation(ctx context.Context, output *json.Encoder, revision time.Time, operation retainedOperation) error {
	store, err := jsonblob.New()
	if err != nil {
		return fmt.Errorf("create update serializer: %w", err)
	}

	// Re-publishing an earlier payload must have a new fingerprint because the
	// importer checks historical update operations as well as the current one.
	digest := sha256.New()
	fmt.Fprintf(digest, "%s\n%s\n%s\n", revision.Format(time.RFC3339Nano), operation.metadata.Kind, operation.metadata.Updater)
	payload := json.NewEncoder(digest)
	if err := payload.Encode(operation.vulnerabilities); err != nil {
		return fmt.Errorf("hash vulnerabilities: %w", err)
	}
	if err := payload.Encode(operation.enrichments); err != nil {
		return fmt.Errorf("hash enrichments: %w", err)
	}
	fingerprint := driver.Fingerprint(fmt.Sprintf("sha256:%x", digest.Sum(nil)))
	switch operation.metadata.Kind {
	case driver.VulnerabilityKind:
		_, err = store.UpdateVulnerabilities(ctx, operation.metadata.Updater, fingerprint, operation.vulnerabilities)
	case driver.EnrichmentKind:
		_, err = store.UpdateEnrichments(ctx, operation.metadata.Updater, fingerprint, operation.enrichments)
	default:
		return fmt.Errorf("unsupported update kind %q", operation.metadata.Kind)
	}
	if err != nil {
		return fmt.Errorf("prepare update for %q: %w", operation.metadata.Updater, err)
	}

	// The production serializer generates a random reference and a wall-clock
	// date. Replace only those envelope values so the archive is reproducible.
	var serialized bytes.Buffer
	if err := store.Store(&serialized); err != nil {
		return fmt.Errorf("serialize update for %q: %w", operation.metadata.Updater, err)
	}
	namespace := uuid.FromBytesOrNil(operation.metadata.Ref[:])
	ref, err := json.Marshal(uuid.NewV5(namespace, string(fingerprint)))
	if err != nil {
		return fmt.Errorf("encode update reference: %w", err)
	}
	date, err := revision.MarshalJSON()
	if err != nil {
		return fmt.Errorf("encode update revision: %w", err)
	}
	decoder := json.NewDecoder(&serialized)
	for {
		var record map[string]json.RawMessage
		if err := decoder.Decode(&record); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("decode serialized update record: %w", err)
		}
		record["Ref"] = ref
		record["Date"] = date
		if err := output.Encode(record); err != nil {
			return fmt.Errorf("write update record: %w", err)
		}
	}
}
