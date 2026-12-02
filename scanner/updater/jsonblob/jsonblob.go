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

var (
	slabPool = sync.Pool{
		New: func() any {
			b := make([]byte, 0, readBufSize)
			return &b
		},
	}
	entryBatchPool = sync.Pool{
		New: func() any {
			s := make([]diskEntry, 0, batchLines)
			return &s
		},
	}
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

// diskEntry is a single vulnerability or enrichment decoded in a single pass.
type diskEntry struct {
	CommonEntry
	Ref        uuid.UUID
	Vuln       *claircore.Vulnerability `json:",omitempty"`
	Enrichment *driver.EnrichmentRecord `json:",omitempty"`
	Kind       driver.UpdateKind
}

type rawBatch struct {
	slabPtr *[]byte
	err     error
}

type decodedBatch struct {
	entriesPtr *[]diskEntry
	err        error
}

// Iterate iterates over each record serialized in the [io.Reader] grouping by
// update operations. It uses single-pass streaming JSON decoding with ordered
// parallel NDJSON batch workers and pooled slab/entry buffers.
func Iterate(r io.Reader) (OperationIter, func() error) {
	var streamErr error

	it := func(yield func(*driver.UpdateOperation, RecordIter) bool) {
		br := bufio.NewReaderSize(r, readBufSize)
		workers := max(1, runtime.GOMAXPROCS(0))
		done := make(chan struct{})
		prodDone := make(chan struct{})
		var closeOnce sync.Once
		stop := func() {
			closeOnce.Do(func() { close(done) })
			<-prodDone
		}

		results := make(chan chan decodedBatch, workers*2)
		sem := make(chan struct{}, workers)

		go func() {
			var workerWG sync.WaitGroup
			defer func() {
				workerWG.Wait()
				close(results)
				close(prodDone)
			}()
			for {
				select {
				case <-done:
					return
				default:
				}
				rb := readRawBatch(br)
				slab := *rb.slabPtr
				if len(slab) == 0 && rb.err == nil {
					putSlab(rb.slabPtr)
					return
				}
				ch := make(chan decodedBatch, 1)
				select {
				case results <- ch:
				case <-done:
					putSlab(rb.slabPtr)
					return
				}
				if len(slab) == 0 {
					putSlab(rb.slabPtr)
					ch <- decodedBatch{err: rb.err}
					return
				}
				select {
				case sem <- struct{}{}:
				case <-done:
					putSlab(rb.slabPtr)
					return
				}
				workerWG.Add(1)
				go func(rb rawBatch, ch chan decodedBatch) {
					defer func() {
						putSlab(rb.slabPtr)
						<-sem
						workerWG.Done()
					}()
					ch <- decodeRawBatch(rb)
				}(rb, ch)
				if rb.err != nil {
					return
				}
			}
		}()

		var (
			curBatchPtr *[]diskEntry
			curBatch    []diskEntry
			curIdx      int
			eof         bool
		)

		releaseCurBatch := func() {
			if curBatchPtr != nil {
				putEntryBatch(curBatchPtr)
				curBatchPtr = nil
				curBatch = nil
			}
		}

		defer func() {
			releaseCurBatch()
			stop()
		}()

		nextEntry := func() (*diskEntry, bool) {
			for curIdx >= len(curBatch) {
				releaseCurBatch()
				if eof || streamErr != nil {
					return nil, false
				}
				ch, ok := <-results
				if !ok {
					eof = true
					return nil, false
				}
				db := <-ch
				curBatchPtr = db.entriesPtr
				if curBatchPtr != nil {
					curBatch = *curBatchPtr
				}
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

func getSlab() *[]byte {
	p := slabPool.Get().(*[]byte)
	*p = (*p)[:0]
	return p
}

func putSlab(p *[]byte) {
	if p == nil || cap(*p) > 4*1024*1024 {
		return
	}
	*p = (*p)[:0]
	slabPool.Put(p)
}

func getEntryBatch() *[]diskEntry {
	p := entryBatchPool.Get().(*[]diskEntry)
	*p = (*p)[:0]
	return p
}

func putEntryBatch(p *[]diskEntry) {
	if p == nil || cap(*p) > 4*batchLines {
		return
	}
	clear(*p)
	*p = (*p)[:0]
	entryBatchPool.Put(p)
}

// readRawBatch reads up to batchLines newline-delimited JSON objects into a
// pooled slab using ReadSlice (zero per-line heap allocations).
func readRawBatch(br *bufio.Reader) rawBatch {
	slabPtr := getSlab()
	slab := *slabPtr
	lines := 0
	var readErr error

	for lines < batchLines {
		frag, err := br.ReadSlice('\n')
		if len(frag) > 0 {
			slab = append(slab, frag...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(bytes.TrimSpace(frag)) > 0 {
			lines++
		}
		if err != nil {
			readErr = err
			break
		}
	}
	*slabPtr = slab
	return rawBatch{slabPtr: slabPtr, err: readErr}
}
