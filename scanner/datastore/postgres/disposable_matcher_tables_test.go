package postgres

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDisposableMatcherTablesOptIn(t *testing.T) {
	for _, value := range []string{"", "false", "TRUE", "1"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv(disposableMatcherDBEnv, value)
			require.NoError(t, enableDisposableMatcherTables(context.Background(), nil))
		})
	}

	t.Setenv(disposableMatcherDBEnv, "true")
	require.ErrorContains(t, enableDisposableMatcherTables(context.Background(), nil), "pool is nil")
}
