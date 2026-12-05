package jsonblob

import (
	"bytes"
	"encoding/json"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/quay/claircore"
	"github.com/quay/claircore/libvuln/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type closeGuardReader struct {
	r      io.Reader
	closed atomic.Bool
	raced  atomic.Bool
}

func (c *closeGuardReader) Read(p []byte) (int, error) {
	if c.closed.Load() {
		c.raced.Store(true)
	}
	return c.r.Read(p)
}

func (c *closeGuardReader) Close() {
	c.closed.Store(true)
}

func TestIterateEarlyStopDrainsProducerBeforeReturn(t *testing.T) {
	ref := uuid.New()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for range 2000 {
		entry := map[string]any{
			"Updater":     "test-upd",
			"Fingerprint": "fp-1",
			"Date":        time.Now().UTC(),
			"Kind":        driver.VulnerabilityKind,
			"Ref":         ref,
			"Vuln": &claircore.Vulnerability{
				Name:    "CVE-2026-0001",
				Updater: "test-upd",
				Package: &claircore.Package{Name: "openssl"},
			},
		}
		require.NoError(t, enc.Encode(entry))
	}

	guard := &closeGuardReader{r: bytes.NewReader(buf.Bytes())}
	iter, iterErr := Iterate(guard)

	seen := 0
	iter(func(_ *driver.UpdateOperation, it RecordIter) bool {
		it(func(_ *claircore.Vulnerability, _ *driver.EnrichmentRecord) bool {
			seen++
			return false // stop immediately on first record
		})
		return false
	})
	// Closing the underlying reader immediately after Iterate returns must
	// never race with the producer goroutine.
	guard.Close()
	assert.Equal(t, 1, seen)
	assert.NoError(t, iterErr())
	assert.False(t, guard.raced.Load(), "producer goroutine read from reader after iterator returned")
}
