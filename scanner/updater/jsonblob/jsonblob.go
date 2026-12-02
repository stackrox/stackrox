// Package jsonblob is a fork of ClairCore's jsonblob with minimal changes to
// support individual record iteration.
//
// TODO(ROX-24333): Remove this package once ClairCore supports it, or become
//                  obsolete by other formats.

package jsonblob

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"runtime"
	"time"

	"github.com/google/uuid"
	"github.com/quay/claircore"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/stackrox/rox/pkg/sync"
)

const (
	readBufSize = 256 * 1024
	batchLines  = 512
)

type iter2[X, Y any] func(yield func(X, Y) bool)

// RecordIter iterates over records of an update operation.
type RecordIter iter2[*claircore.Vulnerability, *driver.EnrichmentRecord]

// OperationIter iterates over operations, offering a nested iterator for records.
type OperationIter iter2[*driver.UpdateOperation, RecordIter]

// CommonEntry is an embedded type that's shared between the "normal" [Entry] type
// and the on-disk JSON produced by the [Store.Store] method.
type CommonEntry struct {
	Updater     string
	Fingerprint driver.Fingerprint
	Date        time.Time
}

// diskEntry is a single vulnerability or enrichment decoded in a single pass
// using Go's encoding/json/v2 (avoiding the double-parse bufShim pattern).
type diskEntry struct {
	CommonEntry
	Ref        uuid.UUID
	Vuln       *claircore.Vulnerability `json:",omitempty"`
	Enrichment *driver.EnrichmentRecord `json:",omitempty"`
	Kind       driver.UpdateKind
}

type rawBatch struct {
	slab  []byte
	spans [][2]int
	err   error
}

type decodedBatch struct {
	entries []diskEntry
	err     error
}

// Iterate iterates over each record serialized in the [io.Reader] grouping by
// update operations. It uses single-pass encoding/json/v2 decoding with
// ordered parallel NDJSON batch workers to saturate available CPU while
// preserving exact operation and record order.
func Iterate(r io.Reader) (OperationIter, func() error) {
	br := bufio.NewReaderSize(r, readBufSize)

	workers := max(1, runtime.GOMAXPROCS(0))
	done := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(done) }) }

	// Ordered pipeline: each batch gets a 1-buffered promise channel pushed into
	// results in read order while workers decode batches concurrently.
	results := make(chan chan decodedBatch, workers*2)
	sem := make(chan struct{}, workers)

	go func() {
		defer close(results)
		for {
			rb := readRawBatch(br)
			if len(rb.spans) == 0 && rb.err == nil {
				return
			}
			ch := make(chan decodedBatch, 1)
			select {
			case results <- ch:
			case <-done:
				return
			}
			if len(rb.spans) == 0 {
				ch <- decodedBatch{err: rb.err}
				return
			}
			select {
			case sem <- struct{}{}:
			case <-done:
				return
			}
			go func(rb rawBatch, ch chan decodedBatch) {
				defer func() { <-sem }()
				ch <- decodeRawBatch(rb)
			}(rb, ch)
			if rb.err != nil {
				return
			}
		}
	}()

	var (
		curBatch []diskEntry
		curIdx   int
		streamErr error
		eof      bool
	)

	nextEntry := func() (*diskEntry, bool) {
		for curIdx >= len(curBatch) {
			if eof || streamErr != nil {
				return nil, false
			}
			ch, ok := <-results
			if !ok {
				eof = true
				return nil, false
			}
			db := <-ch
			curBatch = db.entries
			curIdx = 0
			if db.err != nil {
				if errors.Is(db.err, io.EOF) {
					eof = true
				} else {
					streamErr = db.err
				}
			}
		}
		de := &curBatch[curIdx]
		curIdx++
		return de, true
	}

	cur, hasCur := nextEntry()

	it := func(yield func(*driver.UpdateOperation, RecordIter) bool) {
		defer stop()
		for hasCur {
			op := &driver.UpdateOperation{
				Ref:         cur.Ref,
				Updater:     cur.Updater,
				Fingerprint: cur.Fingerprint,
				Date:        cur.Date,
				Kind:        cur.Kind,
			}
			recIt := func(yieldRec func(*claircore.Vulnerability, *driver.EnrichmentRecord) bool) {
				for hasCur && cur.Ref == op.Ref {
					v, e := cur.Vuln, cur.Enrichment
					if !yieldRec(v, e) {
						return
					}
					cur, hasCur = nextEntry()
				}
			}
			if !yield(op, recIt) {
				return
			}
			for hasCur && cur.Ref == op.Ref {
				cur, hasCur = nextEntry()
			}
		}
	}

	errF := func() error {
		return streamErr
	}

	return it, errF
}

func readRawBatch(br *bufio.Reader) rawBatch {
	var rb rawBatch
	rb.slab = make([]byte, 0, 256*1024)
	rb.spans = make([][2]int, 0, batchLines)
	for len(rb.spans) < batchLines {
		line, err := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			start := len(rb.slab)
			rb.slab = append(rb.slab, trimmed...)
			rb.spans = append(rb.spans, [2]int{start, len(rb.slab)})
		}
		if err != nil {
			rb.err = err
			break
		}
	}
	return rb
}
