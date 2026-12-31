package a

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type customError struct{}

type errorFragment string

func (*customError) Error() string { return "custom" }

type exampleSuite struct {
	suite.Suite
}

func (s *exampleSuite) TestContains() {
	err := doWork()
	s.Contains(err.Error(), "boom")           // want `use assert\.ErrorContains\(t, err, \.\.\.\)`
	s.Assert().Contains(err.Error(), "boom")  // want `use assert\.ErrorContains`
	s.Require().Contains(err.Error(), "boom") // want `use assert\.ErrorContains`

	s.NotContains(err.Error(), "boom")
	s.Contains("boom", err.Error())
}

func (s *exampleSuite) TestNoError() {
	err := doWork()
	if err != nil { // want `use require\.NoError\(t, err\)`
		s.T().Fatal(err)
	}
	s.Run("sub", func() {
		if err != nil { // want `use require\.NoError`
			s.T().Fatal(err)
		}
	})
}

// The functions below are not named Test* because make go-unit-tests also runs this package.

func containsCases(t *testing.T, fragment errorFragment) {
	err := doWork()
	assert.Contains(t, err.Error(), "boom")             // want `use assert\.ErrorContains`
	require.Contains(t, err.Error(), "boom", "message") // want `use assert\.ErrorContains`
	assert.Contains(t, doWork().Error(), "boom")        // want `use assert\.ErrorContains`

	assert.Contains(t, err.Error(), fragment)
	assert.NotContains(t, err.Error(), "boom")
	require.NotContains(t, err.Error(), "boom")
	assert.Contains(t, "boom", "b")
	assert.Contains(t, []string{"boom"}, err.Error())
	assert.Contains(t, strings.ToLower(err.Error()), "boom")
	assert.Contains(t, (&customError{}).Error(), "custom")
	_ = strings.Contains(err.Error(), "boom")
}

func noErrorCases(t *testing.T) {
	err := doWork()
	if err != nil { // want `use require\.NoError\(t, err\)`
		t.Fatal(err)
	}
	if err != nil { // want `use require\.NoError`
		t.Fatalf("failed: %v", err)
	}
	if err != nil { // want `use assert\.NoError`
		t.Error(err)
	}
	t.Run("sub", func(t *testing.T) {
		if err != nil { // want `if !assert\.NoError.*preserve the early return`
			t.Errorf("failed: %v", err)
			return
		}
	})
}

func helper(tb testing.TB, err error) {
	if err != nil { // want `use require\.NoError`
		tb.Fatal(err)
	}
}

func otherShapes(t *testing.T) {
	err := doWork()
	if err == nil {
		t.Fatal("expected an error")
	}
	if err != nil && err.Error() != "boom" {
		t.Fatal(err)
	}
	if err := doWork(); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Log("cleaning up")
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	} else {
		t.Log("ok")
	}
	if custom := (*customError)(nil); custom != nil {
		t.Fatal(custom)
	}
	var custom *customError
	if custom != nil {
		t.Fatal(custom)
	}
}

func selectTimeout(t *testing.T) {
	errC := make(chan error)
	select {
	case err := <-errC:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout")
	}
}

func goroutineCases(t *testing.T) {
	go func() {
		err := doWork()
		if err != nil {
			t.Error(err)
		}
	}()

	var wg sync.WaitGroup
	wg.Go(func() {
		err := doWork()
		if err != nil {
			t.Error(err)
		}
	})
	wg.Wait()

	_ = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := doWork()
		if err != nil {
			t.Error(err)
		}
	})

	err := doWork()
	if err != nil { // want `use require\.NoError`
		t.Fatal(err)
	}
}

func serve(content func(r *http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(content(r)))
	})
}

func callbackCases(t *testing.T) {
	_ = serve(func(r *http.Request) string {
		err := doWork()
		if err != nil {
			t.Error(err)
		}
		return ""
	})

	err := doWork()
	if err != nil { // want `use require\.NoError`
		t.Fatal(err)
	}
}
