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
	entriesPtr := getEntryBatch()
	entries := *entriesPtr
	dec := jsontext.NewDecoder(bytes.NewReader(*rb.slabPtr))
	for {
		var de diskEntry
		err := jsonv2.UnmarshalDecode(dec, &de)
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
