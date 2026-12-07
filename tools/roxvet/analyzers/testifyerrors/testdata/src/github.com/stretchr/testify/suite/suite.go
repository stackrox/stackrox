package suite

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type Suite struct {
	*assert.Assertions
}

func (s *Suite) T() *testing.T { return nil }

func (s *Suite) Run(name string, subtest func()) bool { return true }

func (s *Suite) Assert() *assert.Assertions { return nil }

func (s *Suite) Require() *require.Assertions { return nil }
