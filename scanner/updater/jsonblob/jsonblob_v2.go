//go:build go1.27

package jsonblob

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
)

func decodeRawBatch(rb rawBatch) decodedBatch {
	entries := make([]diskEntry, len(rb.spans))
	for i, sp := range rb.spans {
		line := rb.slab[sp[0]:sp[1]]
		if err := jsonv2.Unmarshal(line, &entries[i]); err != nil {
			if i == 0 && len(rb.spans) > 1 {
				return decodeMultiLineFallback(rb)
			}
			return decodedBatch{entries: entries[:i], err: err}
		}
	}
	return decodedBatch{entries: entries, err: rb.err}
}

func decodeMultiLineFallback(rb rawBatch) decodedBatch {
	dec := jsontext.NewDecoder(bytes.NewReader(rb.slab))
	var entries []diskEntry
	for {
		var de diskEntry
		err := jsonv2.UnmarshalDecode(dec, &de)
		if errors.Is(err, io.EOF) {
			return decodedBatch{entries: entries, err: rb.err}
		}
		if err != nil {
			return decodedBatch{entries: entries, err: err}
		}
		entries = append(entries, de)
	}
}
