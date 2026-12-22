package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAISummaryPromptSize(t *testing.T) {
	const maxPromptChars = 32000 // 32k characters
	promptChars := len([]rune(aiSummaryPrompt))
	require.LessOrEqual(t, promptChars, maxPromptChars,
		"aiSummaryPrompt must be less than 32k characters (got %d chars)", promptChars)
}
