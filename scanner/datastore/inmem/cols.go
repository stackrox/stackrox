package inmem

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"unsafe"
)

const (
	colsFilePattern = "inmem-cols-*.col"
	colsMagic       = "ROXCOL02"
	colsVersion     = 2

	colsHeaderSize  = 32
	colsSecEntryLen = 16
	colsAlign       = 8
)

const (
	flagHasFixed uint8 = 1 << 0
	flagInvert   uint8 = 1 << 1
)

// matchRow holds the hot per-row fields evaluated in rowPasses (16 bytes,
// pointer-free, 4 rows per 64-byte cache line). Rows are stored contiguously
// by (pkgName, kind) so candidate scans are sequential.
type matchRow struct {
	moduleID  int32
	repoID    int32
	rangeIdx  int32 // -1: no range
	distID    int16 // -1: no distribution
	verKindID int8
	flags     uint8 // bit 0: hasFixed, bit 1: invert
}

// rowDetail holds cold per-row fields read only for rows that pass rowPasses
// (20 bytes, pointer-free).
type rowDetail struct {
	advisoryID int32
	pkgVerID   int32
	archID     int32
	fixedID    int32
	archop     uint8
	_          [3]byte
}

// advisoryRec deduplicates advisory/CVE-level metadata shared across all
// packages affected by the same advisory (48 bytes, pointer-free).
type advisoryRec struct {
	issued     int64
	cveID      int32
	updaterID  int32
	descI      int32
	linkI      int32
	sevI       int32
	selfID     int32 // -1: no self alias
	aliasStart int32
	aliasCount int32
	normSev    uint8
	_          [7]byte
}

// verRange packs lower and upper normalized version vectors contiguously
// (80 bytes, pointer-free).
type verRange struct {
	lower [10]int32
	upper [10]int32
}

type colSection int

const (
	secMatchRows colSection = iota
	secRowDetails
	secAdvisories
	secRanges
	secAliasPostings

	colSectionCount
)

const colsMetaSize = colsHeaderSize + int(colSectionCount)*colsSecEntryLen

type colElem interface {
	matchRow | rowDetail | advisoryRec | verRange | int32
}

type colSecMeta struct {
	offset uint64
	count  uint64
}

// colsStore owns the read-only memory-mapped binary file backing a fragment's
// 5 packed pointer-free sections.
type colsStore struct {
	region   *mmapRegion
	fileSize int64
	nrows    int

	matchRows     []matchRow
	rowDetails    []rowDetail
	advisories    []advisoryRec
	ranges        []verRange
	aliasPostings []int32
}

func (c *colsStore) offHeapBytes() int64 {
	if c == nil {
		return 0
	}
	return c.fileSize
}

func (c *colsStore) release() {
	if c != nil && c.region != nil {
		c.region.release()
		runtime.KeepAlive(c)
	}
}

// hostEndian returns 0 on little-endian hosts and 1 on big-endian hosts.
func hostEndian() uint8 {
	var v uint16 = 1
	//nolint:gosec // G103: standard single-byte endianness probe.
	if *(*byte)(unsafe.Pointer(&v)) == 1 {
		return 0
	}
	return 1
}

type colWriter struct {
	w    io.Writer
	off  uint64
	secs [colSectionCount]colSecMeta
	err  error
}

func writeSec[T colElem](cw *colWriter, sec colSection, src []T) {
	if cw.err != nil {
		return
	}
	cw.secs[sec] = colSecMeta{offset: cw.off, count: uint64(len(src))}
	if len(src) == 0 {
		return
	}
	var zero T
	nbytes := uintptr(len(src)) * unsafe.Sizeof(zero)
	//nolint:gosec // G103: zero-copy serialization of pointer-free packed struct slice.
	raw := unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(src))), nbytes)
	if _, err := cw.w.Write(raw); err != nil {
		cw.err = fmt.Errorf("inmem: writing column section %d: %w", sec, err)
		return
	}
	cw.off += uint64(nbytes)
	if rem := cw.off % colsAlign; rem != 0 {
		pad := colsAlign - rem
		var zeros [colsAlign]byte
		if _, err := cw.w.Write(zeros[:pad]); err != nil {
			cw.err = fmt.Errorf("inmem: padding column section %d: %w", sec, err)
			return
		}
		cw.off += pad
	}
}

// writeColsFile serializes the 5 packed sections of s into an 8-byte-aligned
// binary file in dir, memory-maps it read-only, and returns a colsStore whose
// slices point directly into the mapped region.
func writeColsFile(dir string, s *snapshot) (*colsStore, error) {
	if s.nrows < 0 || s.nrows > math.MaxInt32 {
		return nil, fmt.Errorf("inmem: invalid row count %d", s.nrows)
	}
	f, err := os.CreateTemp(dir, colsFilePattern)
	if err != nil {
		return nil, fmt.Errorf("inmem: creating columns file: %w", err)
	}
	path := f.Name()
	var ok bool
	defer func() {
		if ok {
			return
		}
		if f != nil {
			_ = f.Close()
		}
		if path != "" {
			_ = os.Remove(path)
		}
	}()

	bw := bufio.NewWriterSize(f, blobWriteBufSize)
	var zeroMeta [colsMetaSize]byte
	if _, err := bw.Write(zeroMeta[:]); err != nil {
		return nil, fmt.Errorf("inmem: writing columns header placeholder: %w", err)
	}

	cw := &colWriter{w: bw, off: uint64(colsMetaSize)}
	writeSec(cw, secMatchRows, s.matchRows)
	writeSec(cw, secRowDetails, s.rowDetails)
	writeSec(cw, secAdvisories, s.advisories)
	writeSec(cw, secRanges, s.ranges)
	writeSec(cw, secAliasPostings, s.aliasPostings)
	if cw.err != nil {
		return nil, cw.err
	}
	if err := bw.Flush(); err != nil {
		return nil, fmt.Errorf("inmem: flushing columns file: %w", err)
	}

	var meta [colsMetaSize]byte
	copy(meta[0:8], colsMagic)
	binary.LittleEndian.PutUint32(meta[8:12], colsVersion)
	meta[12] = hostEndian()
	binary.LittleEndian.PutUint32(meta[16:20], uint32(colSectionCount))
	binary.LittleEndian.PutUint32(meta[20:24], uint32(s.nrows))
	for i, sec := range cw.secs {
		base := colsHeaderSize + i*colsSecEntryLen
		binary.LittleEndian.PutUint64(meta[base:base+8], sec.offset)
		binary.LittleEndian.PutUint64(meta[base+8:base+16], sec.count)
	}
	if _, err := f.WriteAt(meta[:], 0); err != nil {
		return nil, fmt.Errorf("inmem: writing columns header: %w", err)
	}

	closeErr := f.Close()
	f = nil
	if closeErr != nil {
		return nil, fmt.Errorf("inmem: closing columns file: %w", closeErr)
	}

	region, err := mapColsRegion(path, int64(cw.off))
	if err != nil {
		return nil, err
	}
	path = "" // ownership transferred to region

	cs, err := parseCols(region, int64(cw.off))
	if err != nil {
		region.release()
		return nil, err
	}
	attachCleanup(region, cs)
	ok = true
	return cs, nil
}

func mapColsRegion(path string, size int64) (*mmapRegion, error) {
	if size <= 0 {
		_ = os.Remove(path)
		return nil, errors.New("inmem: empty columns file")
	}
	return mapFile(path, size, false)
}

type colReader struct {
	data []byte
	secs [colSectionCount]colSecMeta
	err  error
}

func readSec[T colElem](cr *colReader, sec colSection) []T {
	if cr.err != nil {
		return nil
	}
	meta := cr.secs[sec]
	if meta.count == 0 {
		return nil
	}
	if meta.offset%colsAlign != 0 {
		cr.err = fmt.Errorf("inmem: unaligned column section %d offset %d", sec, meta.offset)
		return nil
	}
	var zero T
	elemSize := uint64(unsafe.Sizeof(zero))
	if meta.count > uint64(len(cr.data))/elemSize {
		cr.err = fmt.Errorf("inmem: column section %d count overflow (%d)", sec, meta.count)
		return nil
	}
	nbytes := meta.count * elemSize
	if meta.offset > uint64(len(cr.data)) || nbytes > uint64(len(cr.data))-meta.offset {
		cr.err = fmt.Errorf("inmem: column section %d out of bounds (off=%d len=%d file=%d)", sec, meta.offset, nbytes, len(cr.data))
		return nil
	}
	//nolint:gosec // G103: bounds- and alignment-checked read-only mmap view of pointer-free structs.
	return unsafe.Slice((*T)(unsafe.Pointer(&cr.data[meta.offset])), meta.count)
}

// parseCols validates the binary header, endianness, section bounds, and
// cross-section row counts of a mapped columns file and binds typed read-only
// slices into region.data().
func parseCols(region *mmapRegion, fileSize int64) (*colsStore, error) {
	data := region.data()
	if len(data) < colsMetaSize {
		return nil, fmt.Errorf("inmem: columns file too short (%d < %d)", len(data), colsMetaSize)
	}
	if string(data[0:8]) != colsMagic {
		return nil, fmt.Errorf("inmem: invalid columns magic %q", string(data[0:8]))
	}
	if ver := binary.LittleEndian.Uint32(data[8:12]); ver != colsVersion {
		return nil, fmt.Errorf("inmem: unsupported columns version %d (want %d)", ver, colsVersion)
	}
	if endian := data[12]; endian != hostEndian() {
		return nil, fmt.Errorf("inmem: columns endianness mismatch (file=%d, host=%d)", endian, hostEndian())
	}
	if nsec := binary.LittleEndian.Uint32(data[16:20]); nsec != uint32(colSectionCount) {
		return nil, fmt.Errorf("inmem: unexpected columns section count %d (want %d)", nsec, colSectionCount)
	}
	nrows := int(binary.LittleEndian.Uint32(data[20:24]))

	cr := &colReader{data: data}
	for i := range cr.secs {
		base := colsHeaderSize + i*colsSecEntryLen
		cr.secs[i] = colSecMeta{
			offset: binary.LittleEndian.Uint64(data[base : base+8]),
			count:  binary.LittleEndian.Uint64(data[base+8 : base+16]),
		}
	}

	cs := &colsStore{
		region:        region,
		fileSize:      fileSize,
		nrows:         nrows,
		matchRows:     readSec[matchRow](cr, secMatchRows),
		rowDetails:    readSec[rowDetail](cr, secRowDetails),
		advisories:    readSec[advisoryRec](cr, secAdvisories),
		ranges:        readSec[verRange](cr, secRanges),
		aliasPostings: readSec[int32](cr, secAliasPostings),
	}
	if cr.err != nil {
		return nil, cr.err
	}
	if len(cs.matchRows) != nrows {
		return nil, fmt.Errorf("inmem: matchRows length %d != nrows %d", len(cs.matchRows), nrows)
	}
	if len(cs.rowDetails) != nrows {
		return nil, fmt.Errorf("inmem: rowDetails length %d != nrows %d", len(cs.rowDetails), nrows)
	}
	return cs, nil
}
