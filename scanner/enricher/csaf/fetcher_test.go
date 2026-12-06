package csaf

import (
	"bufio"
	"bytes"
	"testing"

	"github.com/klauspost/compress/snappy"
	"github.com/quay/claircore/test"
	testvex "github.com/quay/claircore/test/vex"
	"github.com/quay/claircore/toolkit/types/csaf"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFetchEnrichment(t *testing.T) {
	ctx := test.Logging(t)
	root, c := testvex.ServeSecDB(ctx, t, "testdata/server.txtar")
	enricher := &Enricher{}
	err := enricher.Configure(ctx, func(v interface{}) error {
		cf := v.(*Config)
		cf.URL = root + "/"
		return nil
	}, c)
	require.NoError(t, err)

	data, fp, err := enricher.FetchEnrichment(ctx, "")
	require.NoError(t, err, "error Fetching, cannot continue")
	t.Cleanup(func() {
		if err := data.Close(); err != nil {
			t.Errorf("error closing data: %v", err)
		}
	})
	// Check fingerprint.
	f, err := parseFingerprint(fp)
	assert.NoError(t, err, "fingerprint cannot be parsed")
	if f.changesEtag != "something" {
		t.Errorf("bad etag for the changes.csv endpoint: %s", f.changesEtag)
	}

	// Check saved vulns
	expectedLnCt := 2
	lnCt := 0
	r := bufio.NewReader(snappy.NewReader(data))
	for b, err := r.ReadBytes('\n'); err == nil; b, err = r.ReadBytes('\n') {
		_, err := csaf.Parse(bytes.NewReader(b))
		assert.NoError(t, err)
		lnCt++
	}
	if lnCt != expectedLnCt {
		t.Errorf("got %d entries but expected %d", lnCt, expectedLnCt)
	}
}
