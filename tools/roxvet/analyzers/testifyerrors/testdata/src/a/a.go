package a

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func doWork() error { return errors.New("boom") }

func helperOutsideTestFile(t testing.TB) {
	err := doWork()
	if err != nil {
		t.Fatal(err)
	}
	assert.Contains(t, err.Error(), "boom")
}
