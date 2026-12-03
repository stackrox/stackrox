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

	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
	"github.com/quay/claircore"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/quay/claircore/libvuln/jsonblob"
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
		return err
	}
	defer compressed.Close()
	reader, err := zstd.NewReader(compressed, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return err
	}
	defer reader.Close()

	operations, readErr := importer.Iterate(&checkedRecords{decoder: json.NewDecoder(reader)})
	for operation, records := range operations {
		if operation.Ref == uuid.Nil || operation.Updater == "" || operation.Date.IsZero() {
			return fmt.Errorf("invalid update operation in %q", source.Name)
		}
		for vulnerability, enrichment := range records {
			if err := ctx.Err(); err != nil {
				return err
			}
			if vulnerability == nil && enrichment == nil {
				return fmt.Errorf("unsupported update kind %q in %q", operation.Kind, source.Name)
			}
			if err := consume(operation, vulnerability, enrichment); err != nil {
				return err
			}
		}
	}
	return readErr()
}

// checkedRecords verifies each envelope before the production reader decodes
// its payload. That reader reuses an envelope, so a missing field could
// otherwise inherit a value from the preceding record.
type checkedRecords struct {
	decoder *json.Decoder
	pending []byte
}

func (r *checkedRecords) Read(output []byte) (int, error) {
	if len(r.pending) == 0 {
		var record json.RawMessage
		if err := r.decoder.Decode(&record); err != nil {
			return 0, err
		}
		if err := checkRecord(record); err != nil {
			return 0, err
		}
		r.pending = append(record, '\n')
	}
	read := copy(output, r.pending)
	r.pending = r.pending[read:]
	return read, nil
}

func checkRecord(record []byte) error {
	var envelope struct {
		Updater, Ref, Date, Fingerprint *string
		Kind                            driver.UpdateKind
		Vuln                            *struct {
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
	if envelope.Updater != nil && envelope.Ref != nil && envelope.Date != nil && envelope.Fingerprint != nil {
		switch envelope.Kind {
		case driver.VulnerabilityKind:
			if envelope.Vuln != nil && envelope.Vuln.Package != nil && envelope.Vuln.Package.Name != nil {
				return nil
			}
		case driver.EnrichmentKind:
			if enrichment := envelope.Enrichment; enrichment != nil && (enrichment.Tags == nil) == (enrichment.Enrichment == nil) {
				return nil
			}
		}
	}
	return errors.New("invalid importer record")
}

func writeArchive(ctx context.Context, output io.Writer, revision time.Time, members []string, visit func(string, recordConsumer) error) error {
	archive := zip.NewWriter(output)
	for _, name := range members {
		header := &zip.FileHeader{Name: name, Method: zip.Store, Modified: revision.UTC()}
		header.SetMode(0o644)
		member, err := archive.CreateHeader(header)
		if err != nil {
			return err
		}
		compressed, err := zstd.NewWriter(member, zstd.WithEncoderConcurrency(1))
		if err != nil {
			return err
		}
		err = writeMember(ctx, compressed, revision.UTC(), func(emit recordConsumer) error {
			return visit(name, emit)
		})
		if err := errors.Join(err, compressed.Close()); err != nil {
			return fmt.Errorf("writing %s: %w", name, err)
		}
	}
	return archive.Close()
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
	if err := visit(func(operation *driver.UpdateOperation, vulnerability *claircore.Vulnerability, enrichment *driver.EnrichmentRecord) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if current.metadata == nil || current.metadata.Ref != operation.Ref {
			if current.metadata != nil {
				if err := writeOperation(ctx, encoder, revision, current); err != nil {
					return err
				}
			}
			current = retainedOperation{metadata: operation}
		}
		if vulnerability != nil {
			current.vulnerabilities = append(current.vulnerabilities, vulnerability)
		} else {
			current.enrichments = append(current.enrichments, *enrichment)
		}
		return nil
	}); err != nil {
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
		return err
	}

	// Re-publishing an earlier payload must have a new fingerprint because the
	// importer checks historical update operations as well as the current one.
	digest := sha256.New()
	fmt.Fprintf(digest, "%s\n%s\n%s\n", revision.Format(time.RFC3339Nano), operation.metadata.Kind, operation.metadata.Updater)
	payload := json.NewEncoder(digest)
	if err := payload.Encode(operation.vulnerabilities); err != nil {
		return err
	}
	if err := payload.Encode(operation.enrichments); err != nil {
		return err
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
		return err
	}

	// The production serializer generates a random reference and a wall-clock
	// date. Replace only those envelope values so the archive is reproducible.
	var serialized bytes.Buffer
	if err := store.Store(&serialized); err != nil {
		return err
	}
	ref, err := json.Marshal(uuid.NewSHA1(operation.metadata.Ref, []byte(fingerprint)))
	if err != nil {
		return err
	}
	date, err := revision.MarshalJSON()
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(&serialized)
	for {
		var record map[string]json.RawMessage
		if err := decoder.Decode(&record); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		record["Ref"] = ref
		record["Date"] = date
		if err := output.Encode(record); err != nil {
			return err
		}
	}
}
