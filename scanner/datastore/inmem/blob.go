package inmem

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"

	"github.com/hashicorp/golang-lru/v2/simplelru"
	"github.com/klauspost/compress/zstd"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/stackrox/rox/pkg/sync"
	"golang.org/x/sys/unix"
)

const (
	displayBlobPattern      = "inmem-display-*.blob"
	enrichBlobPattern       = "inmem-enrich-*.blob"
	blobWriteBufSize        = 256 * 1024
	blockTargetSize         = 16 * 1024
	blockCacheMaxEntries    = 8192
	blockCacheMaxBytes      = 32 * 1024 * 1024 // 32 MiB decoded block budget
	blockCacheMaxEntryBytes = 64 * 1024        // bypass cache for oversized standalone blocks
	displayDedupMaxEntries  = 1 << 20
	displayDedupMaxBytes    = 16 * 1024 * 1024 // 16 MiB raw display text budget per builder
)

// zstd encoder/decoder and the shared byte-bounded block LRU cache are safe
// for concurrent use across all fragments and scans.
var (
	blobEnc    *zstd.Encoder
	blobDec    *zstd.Decoder
	blockCache *byteBlockCache
	nextBlobID atomic.Uint64
)

type blockCacheKey struct {
	blobID uint64
	block  uint32
}

// byteBlockCache enforces both a total byte budget and a per-entry byte ceiling
// on decompressed blocks so oversized standalone items cannot inflate heap use.
type byteBlockCache struct {
	mu            sync.Mutex
	lru           *simplelru.LRU[blockCacheKey, []byte]
	curBytes      int64
	maxBytes      int64
	maxEntryBytes int64
}

func newByteBlockCache(maxEntries int, maxBytes, maxEntryBytes int64) (*byteBlockCache, error) {
	c := &byteBlockCache{
		maxBytes:      maxBytes,
		maxEntryBytes: maxEntryBytes,
	}
	l, err := simplelru.NewLRU[blockCacheKey, []byte](maxEntries, func(_ blockCacheKey, v []byte) {
		c.curBytes -= int64(len(v))
	})
	if err != nil {
		return nil, err
	}
	c.lru = l
	return c, nil
}

func (c *byteBlockCache) Get(key blockCacheKey) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lru.Get(key)
}

func (c *byteBlockCache) Add(key blockCacheKey, val []byte) {
	sz := int64(len(val))
	if sz > c.maxEntryBytes || sz > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.lru.Peek(key); ok {
		c.curBytes -= int64(len(existing))
	}
	for c.curBytes+sz > c.maxBytes && c.lru.Len() > 0 {
		c.lru.RemoveOldest()
	}
	c.lru.Add(key, val)
	c.curBytes += sz
}

func init() {
	var err error
	blobEnc, err = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		panic(fmt.Errorf("inmem: initializing zstd encoder: %w", err))
	}
	blobDec, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(0))
	if err != nil {
		panic(fmt.Errorf("inmem: initializing zstd decoder: %w", err))
	}
	blockCache, err = newByteBlockCache(blockCacheMaxEntries, blockCacheMaxBytes, blockCacheMaxEntryBytes)
	if err != nil {
		panic(fmt.Errorf("inmem: initializing block LRU cache: %w", err))
	}
}

// cleanStaleBlobs removes leftover display, enrichment, and column files from
// dir (e.g., after an unclean process termination).
func cleanStaleBlobs(dir string) {
	for _, pattern := range []string{displayBlobPattern, enrichBlobPattern, colsFilePattern} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			slog.Warn("searching for stale inmem files", "dir", dir, "pattern", pattern, "reason", err)
			continue
		}
		for _, p := range matches {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				slog.Warn("removing stale inmem file", "file", p, "reason", err)
			}
		}
	}
}

// mmapHandle is shared by mmapRegion and the GC runtime.AddCleanup fallback so
// unix.Munmap and os.Remove execute at most once even if explicit release()
// races with GC finalization.
type mmapHandle struct {
	data  []byte
	path  string
	freed atomic.Bool
}

func (h *mmapHandle) free() {
	if h == nil || !h.freed.CompareAndSwap(false, true) {
		return
	}
	if h.data != nil {
		_ = unix.Munmap(h.data)
	}
	if h.path != "" {
		_ = os.Remove(h.path)
	}
}

// mmapRegion owns a memory-mapped, read-only blob or column file.
type mmapRegion struct {
	handle  *mmapHandle
	cleanup runtime.Cleanup
}

func (r *mmapRegion) data() []byte {
	if r == nil || r.handle == nil {
		return nil
	}
	return r.handle.data
}

// release unmaps the region and removes its file. Safe to call multiple times
// and concurrently with GC-scheduled cleanup.
func (r *mmapRegion) release() {
	if r == nil {
		return
	}
	r.cleanup.Stop()
	r.handle.free()
}

// attachCleanup registers a GC cleanup as a safety net in case a Store is
// abandoned without Close. The cleanup captures only r.handle (never obj or r).
func attachCleanup[T any](r *mmapRegion, obj *T) {
	if r == nil || r.handle == nil {
		return
	}
	h := r.handle
	r.cleanup = runtime.AddCleanup(obj, func(h *mmapHandle) { h.free() }, h)
}

// mapFile memory-maps path read-only. When randomAccess is true it hints
// MADV_RANDOM so block reads do not trigger kernel readahead.
func mapFile(path string, size int64, randomAccess bool) (*mmapRegion, error) {
	if size == 0 {
		_ = os.Remove(path)
		return &mmapRegion{}, nil
	}
	fd, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("inmem: opening file for mmap: %w", err)
	}
	data, mmapErr := unix.Mmap(int(fd.Fd()), 0, int(size), unix.PROT_READ, unix.MAP_SHARED)
	closeErr := fd.Close()
	if mmapErr != nil {
		return nil, fmt.Errorf("inmem: mmap file: %w", mmapErr)
	}
	if closeErr != nil {
		_ = unix.Munmap(data)
		return nil, fmt.Errorf("inmem: closing mmap fd: %w", closeErr)
	}
	if randomAccess {
		_ = unix.Madvise(data, unix.MADV_RANDOM)
	}
	return &mmapRegion{handle: &mmapHandle{data: data, path: path}}, nil
}

// blockRef locates an item inside a blockBlob without Go pointers.
type blockRef struct {
	block uint32
	off   uint32
	ln    uint32
}

// blockBlob is an immutable, 16 KiB zstd block-compressed off-heap file backed
// by a read-only mmapRegion and a shared LRU cache of decompressed blocks.
type blockBlob struct {
	id       uint64
	region   *mmapRegion
	blockOff []int64 // len = numBlocks + 1
	fileSize int64
}

func (b *blockBlob) readItem(ref blockRef) ([]byte, error) {
	if b == nil || ref.ln == 0 {
		return nil, nil
	}
	if int(ref.block)+1 >= len(b.blockOff) {
		return nil, fmt.Errorf("inmem: block %d out of range", ref.block)
	}
	key := blockCacheKey{blobID: b.id, block: ref.block}
	blk, ok := blockCache.Get(key)
	if !ok {
		raw := b.region.data()
		lo, hi := b.blockOff[ref.block], b.blockOff[ref.block+1]
		if lo < 0 || hi < lo || hi > int64(len(raw)) {
			return nil, fmt.Errorf("inmem: block %d bounds [%d:%d] exceed blob size %d", ref.block, lo, hi, len(raw))
		}
		var err error
		blk, err = blobDec.DecodeAll(raw[lo:hi], nil)
		runtime.KeepAlive(b)
		if err != nil {
			return nil, err
		}
		if b.id != 0 {
			blockCache.Add(key, blk)
		}
	}
	end := uint64(ref.off) + uint64(ref.ln)
	if end > uint64(len(blk)) {
		return nil, fmt.Errorf("inmem: item [%d:%d] exceeds block length %d", ref.off, end, len(blk))
	}
	return blk[ref.off:end], nil
}

func (b *blockBlob) offHeapBytes() int64 {
	if b == nil {
		return 0
	}
	return b.fileSize
}

func (b *blockBlob) release() {
	if b != nil && b.region != nil {
		b.region.release()
		runtime.KeepAlive(b)
	}
}

// blockWriter packs items into ~16 KiB uncompressed blocks, compresses each
// block once with zstd into a reusable scratch buffer, and writes to a temp
// file.
type blockWriter struct {
	f        *os.File
	bw       *bufio.Writer
	path     string
	off      int64
	maxBytes int64
	kindName string

	buf      []byte
	encBuf   []byte
	blockOff []int64
}

func newBlockWriter(dir, pattern, kindName string, maxBytes int64) (*blockWriter, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, fmt.Errorf("inmem: creating %s blob: %w", kindName, err)
	}
	return &blockWriter{
		f:        f,
		bw:       bufio.NewWriterSize(f, blobWriteBufSize),
		path:     f.Name(),
		maxBytes: maxBytes,
		kindName: kindName,
		buf:      make([]byte, 0, blockTargetSize),
		blockOff: []int64{0},
	}, nil
}

func (w *blockWriter) abort() {
	if w.f != nil {
		_ = w.f.Close()
		w.f = nil
		w.bw = nil
	}
	if w.path != "" {
		_ = os.Remove(w.path)
		w.path = ""
	}
}

func (w *blockWriter) flushBlock() error {
	if len(w.buf) == 0 {
		return nil
	}
	w.encBuf = blobEnc.EncodeAll(w.buf, w.encBuf[:0])
	if w.maxBytes > 0 && w.off+int64(len(w.encBuf)) > w.maxBytes {
		return fmt.Errorf("inmem: %s blob exceeds max_offheap_bytes limit (%d)", w.kindName, w.maxBytes)
	}
	if _, err := w.bw.Write(w.encBuf); err != nil {
		return fmt.Errorf("inmem: writing %s blob: %w", w.kindName, err)
	}
	w.off += int64(len(w.encBuf))
	w.blockOff = append(w.blockOff, w.off)
	w.buf = w.buf[:0]
	return nil
}

func (w *blockWriter) appendBytes(p []byte) (blockRef, error) {
	if len(p) == 0 {
		return blockRef{}, nil
	}
	if len(p) > math.MaxUint32 {
		return blockRef{}, fmt.Errorf("inmem: %s item exceeds uint32 (%d bytes)", w.kindName, len(p))
	}
	if len(w.buf) > 0 && len(w.buf)+len(p) > blockTargetSize {
		if err := w.flushBlock(); err != nil {
			return blockRef{}, err
		}
	}
	blockIdx := uint32(len(w.blockOff) - 1)
	ref := blockRef{
		block: blockIdx,
		off:   uint32(len(w.buf)),
		ln:    uint32(len(p)),
	}
	w.buf = append(w.buf, p...)
	return ref, nil
}

func (w *blockWriter) appendString(s string) (blockRef, error) {
	if len(s) == 0 {
		return blockRef{}, nil
	}
	if len(s) > math.MaxUint32 {
		return blockRef{}, fmt.Errorf("inmem: %s item exceeds uint32 (%d bytes)", w.kindName, len(s))
	}
	if len(w.buf) > 0 && len(w.buf)+len(s) > blockTargetSize {
		if err := w.flushBlock(); err != nil {
			return blockRef{}, err
		}
	}
	blockIdx := uint32(len(w.blockOff) - 1)
	ref := blockRef{
		block: blockIdx,
		off:   uint32(len(w.buf)),
		ln:    uint32(len(s)),
	}
	w.buf = append(w.buf, s...)
	return ref, nil
}

func (w *blockWriter) finish() (*blockBlob, error) {
	if err := w.flushBlock(); err != nil {
		w.abort()
		return nil, err
	}
	if err := w.bw.Flush(); err != nil {
		w.abort()
		return nil, fmt.Errorf("inmem: flushing %s blob: %w", w.kindName, err)
	}
	err := w.f.Close()
	w.f = nil
	w.bw = nil
	if err != nil {
		w.abort()
		return nil, fmt.Errorf("inmem: closing %s blob: %w", w.kindName, err)
	}
	region, err := mapFile(w.path, w.off, true)
	if err != nil {
		w.abort()
		return nil, err
	}
	w.path = ""
	bb := &blockBlob{
		id:       nextBlobID.Add(1),
		region:   region,
		blockOff: w.blockOff,
		fileSize: w.off,
	}
	attachCleanup(region, bb)
	return bb, nil
}

// displayStore holds cold display fields (description, links) in a 16 KiB
// block-compressed off-heap file.
type displayStore struct {
	blob     *blockBlob
	descRefs []blockRef
	linkRefs []blockRef
}

func (d *displayStore) decode(refs []blockRef, i int32) (string, error) {
	if d == nil || i < 0 || int(i) >= len(refs) {
		return "", nil
	}
	b, err := d.blob.readItem(refs[i])
	if err != nil {
		return "", fmt.Errorf("inmem: decoding display blob entry %d: %w", i, err)
	}
	return string(b), nil
}

func (d *displayStore) description(i int32) (string, error) { return d.decode(d.descRefs, i) }
func (d *displayStore) links(i int32) (string, error)       { return d.decode(d.linkRefs, i) }

func (d *displayStore) offHeapBytes() int64 {
	if d == nil {
		return 0
	}
	return d.blob.offHeapBytes()
}

func (d *displayStore) release() {
	if d != nil && d.blob != nil {
		d.blob.release()
	}
}

// displayDedup deduplicates display strings with exact string equality while
// capping retained raw string bytes during fragment builds.
type displayDedup struct {
	lru      *simplelru.LRU[string, int32]
	curBytes int64
	maxBytes int64
	nextID   int32
}

func newDisplayDedup(maxBytes int64) (*displayDedup, error) {
	d := &displayDedup{maxBytes: maxBytes}
	l, err := simplelru.NewLRU[string, int32](displayDedupMaxEntries, func(k string, _ int32) {
		d.curBytes -= int64(len(k))
	})
	if err != nil {
		return nil, err
	}
	d.lru = l
	return d, nil
}

func (d *displayDedup) id(s string) (id int32, isNew bool) {
	if existing, ok := d.lru.Get(s); ok {
		return existing, false
	}
	if d.nextID == math.MaxInt32 {
		panic(fmt.Errorf("inmem: display dictionary overflow (%d)", d.nextID))
	}
	id = d.nextID
	d.nextID++
	sz := int64(len(s))
	if sz <= d.maxBytes {
		for d.curBytes+sz > d.maxBytes && d.lru.Len() > 0 {
			d.lru.RemoveOldest()
		}
		d.lru.Add(s, id)
		d.curBytes += sz
	}
	return id, true
}

type displayBuilder struct {
	bw       *blockWriter
	descIx   *displayDedup
	linkIx   *displayDedup
	descRefs []blockRef
	linkRefs []blockRef
}

func newDisplayBuilder(dir string, maxBytes int64) (*displayBuilder, error) {
	bw, err := newBlockWriter(dir, displayBlobPattern, "display", maxBytes)
	if err != nil {
		return nil, err
	}
	descIx, err := newDisplayDedup(displayDedupMaxBytes)
	if err != nil {
		bw.abort()
		return nil, err
	}
	linkIx, err := newDisplayDedup(displayDedupMaxBytes)
	if err != nil {
		bw.abort()
		return nil, err
	}
	return &displayBuilder{
		bw:     bw,
		descIx: descIx,
		linkIx: linkIx,
	}, nil
}

func (b *displayBuilder) abort() {
	if b.bw != nil {
		b.bw.abort()
	}
}

func (b *displayBuilder) write(desc, links string) (di, li int32, err error) {
	if di, err = b.appendStr(b.descIx, &b.descRefs, desc); err != nil {
		return 0, 0, err
	}
	if li, err = b.appendStr(b.linkIx, &b.linkRefs, links); err != nil {
		return 0, 0, err
	}
	return di, li, nil
}

func (b *displayBuilder) appendStr(ix *displayDedup, refs *[]blockRef, s string) (int32, error) {
	id, isNew := ix.id(s)
	if !isNew {
		return id, nil
	}
	ref, err := b.bw.appendString(s)
	if err != nil {
		return 0, err
	}
	*refs = append(*refs, ref)
	return id, nil
}

func (b *displayBuilder) finish() (*displayStore, error) {
	bb, err := b.bw.finish()
	if err != nil {
		return nil, err
	}
	return &displayStore{
		blob:     bb,
		descRefs: b.descRefs,
		linkRefs: b.linkRefs,
	}, nil
}

// encodeEnrichPayload packs tags and payload into a single self-contained byte
// slice so enrichStore.recs remains 100% pointer-free (noscan for Go GC).
func encodeEnrichPayload(dst []byte, tags []string, payload []byte) []byte {
	dst = binary.AppendUvarint(dst[:0], uint64(len(tags)))
	for _, t := range tags {
		dst = binary.AppendUvarint(dst, uint64(len(t)))
		dst = append(dst, t...)
	}
	dst = append(dst, payload...)
	return dst
}

// decodeEnrichPayload unpacks an enrichment record into freshly allocated Tags
// and Enrichment slices isolated from the shared block cache.
func decodeEnrichPayload(data []byte) ([]string, []byte, error) {
	nTags, n := binary.Uvarint(data)
	if n <= 0 {
		return nil, nil, errors.New("invalid tag count varint")
	}
	pos := n
	var tags []string
	if nTags > 0 {
		tags = make([]string, 0, nTags)
		for range nTags {
			tLen, m := binary.Uvarint(data[pos:])
			if m <= 0 || tLen > uint64(len(data)-pos-m) {
				return nil, nil, errors.New("truncated enrichment tag")
			}
			pos += m
			tags = append(tags, string(data[pos:pos+int(tLen)]))
			pos += int(tLen)
		}
	}
	return tags, bytes.Clone(data[pos:]), nil
}

// enrichStore holds enrichment payloads off-heap for a single updater kind and
// mirrors Postgres GetEnrichment semantics: records whose tags overlap the
// query tags, latest update operation, LIMIT 1.
type enrichStore struct {
	refs   atomic.Int64
	blob   *blockBlob
	recs   []blockRef // pointer-free (noscan)
	tagIdx map[string]int32
}

func (e *enrichStore) retain() {
	if e != nil {
		e.refs.Add(1)
	}
}

func (e *enrichStore) release() {
	if e != nil && e.refs.Add(-1) == 0 && e.blob != nil {
		e.blob.release()
	}
}

func (e *enrichStore) GetEnrichment(tags []string) ([]driver.EnrichmentRecord, error) {
	if e == nil || len(e.tagIdx) == 0 {
		return nil, nil
	}
	for _, tag := range tags {
		idx, ok := e.tagIdx[tag]
		if !ok {
			continue
		}
		rec, err := decodeEnrichRecord(e, int(idx))
		if err != nil {
			return nil, err
		}
		return []driver.EnrichmentRecord{rec}, nil
	}
	return nil, nil
}

func decodeEnrichRecord(e *enrichStore, i int) (driver.EnrichmentRecord, error) {
	raw, err := e.blob.readItem(e.recs[i])
	if err != nil {
		return driver.EnrichmentRecord{}, fmt.Errorf("inmem: decoding enrichment record %d: %w", i, err)
	}
	tags, payload, err := decodeEnrichPayload(raw)
	if err != nil {
		return driver.EnrichmentRecord{}, fmt.Errorf("inmem: decoding enrichment record %d: %w", i, err)
	}
	return driver.EnrichmentRecord{Tags: tags, Enrichment: payload}, nil
}

func (e *enrichStore) offHeapBytes() int64 {
	if e == nil {
		return 0
	}
	return e.blob.offHeapBytes()
}

type enrichBuilder struct {
	bw      *blockWriter
	recs    []blockRef
	tagIdx  map[string]int32
	scratch []byte
}

func newEnrichBuilder(dir string, maxBytes int64) (*enrichBuilder, error) {
	bw, err := newBlockWriter(dir, enrichBlobPattern, "enrichment", maxBytes)
	if err != nil {
		return nil, err
	}
	return &enrichBuilder{
		bw:     bw,
		tagIdx: map[string]int32{},
	}, nil
}

func (b *enrichBuilder) abort() {
	if b.bw != nil {
		b.bw.abort()
	}
}

func (b *enrichBuilder) add(tags []string, payload []byte) error {
	if len(b.recs) >= math.MaxInt32 {
		return fmt.Errorf("inmem: enrichment record count overflow (%d)", len(b.recs))
	}
	b.scratch = encodeEnrichPayload(b.scratch, tags, payload)
	ref, err := b.bw.appendBytes(b.scratch)
	if err != nil {
		return err
	}
	idx := int32(len(b.recs))
	b.recs = append(b.recs, ref)
	for _, tag := range tags {
		if _, exists := b.tagIdx[tag]; !exists {
			b.tagIdx[tag] = idx
		}
	}
	return nil
}

func (b *enrichBuilder) finish() (*enrichStore, error) {
	bb, err := b.bw.finish()
	if err != nil {
		return nil, err
	}
	e := &enrichStore{
		blob:   bb,
		recs:   b.recs,
		tagIdx: b.tagIdx,
	}
	e.refs.Store(1)
	return e, nil
}
