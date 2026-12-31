//go:build !go1.27

package jsonblob

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

func decodeRawBatch(rb rawBatch) decodedBatch {
	entriesPtr := getEntryBatch()
	entries := *entriesPtr
	dec := json.NewDecoder(bytes.NewReader(*rb.slabPtr))
	for {
		var de diskEntry
		err := dec.Decode(&de)
		if errors.Is(err, io.EOF) {
			*entriesPtr = entries
			return decodedBatch{entriesPtr: entriesPtr, err: rb.err}
		}
		if err != nil {
			*entriesPtr = entries
			return decodedBatch{entriesPtr: entriesPtr, err: err}
		}
		entries = append(entries, de)
	}
}
