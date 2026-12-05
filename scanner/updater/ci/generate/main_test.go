package main

import (
	"archive/zip"
	"bytes"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestArchiveRevisionZIPBounds(t *testing.T) {
	first := time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)
	last := time.Unix(math.MaxUint32-1, 0).UTC() // Last even second in the extended timestamp.
	for _, timestamp := range []time.Time{first, last} {
		revision, err := archiveRevision(timestamp, "")
		require.NoError(t, err)
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		_, err = w.CreateHeader(&zip.FileHeader{Name: "feed", Modified: revision})
		require.NoError(t, err)
		require.NoError(t, w.Close())
		r, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)
		require.True(t, timestamp.Equal(r.File[0].Modified))
	}
	for _, timestamp := range []time.Time{first.Add(-2 * time.Second), last.Add(time.Second)} {
		_, err := archiveRevision(timestamp, "")
		require.Error(t, err)
	}
}
