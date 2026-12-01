package main

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const workflow = `
on: push
defaults:
  run:
    shell: bash
jobs:
  test:
    runs-on: ubuntu-latest
    env:
      NOT_A_SCRIPT: ${{ github.sha }}
    steps:
    - name: inline
      run: echo ${{ matrix.name }}
    - name: block
      if: ${{ always() }}
      env:
        SAFE: ${{ github.repository }}
      run: |
        echo "$SAFE"
        gh pr edit --repo "${{ github.repository }}"
        echo ${{   matrix.name   }}
    - name: python
      shell: python
      run: |
        post.run(['${{ env.ARTIFACT_DIR }}'])
`

const action = `
runs:
  using: composite
  steps:
  - run: echo "${{ inputs.directory }}"
    shell: bash
`

func TestScan(t *testing.T) {
	fsys := fstest.MapFS{
		".github/workflows/ci.yaml":         {Data: []byte(workflow)},
		".github/actions/thing/action.yaml": {Data: []byte(action)},
		".github/workflows/README.md":       {Data: []byte("run: ${{ ignored }}")},
	}

	found, err := scan(fsys)
	require.NoError(t, err)

	assert.Equal(t, findings{
		{".github/workflows/ci.yaml", "matrix.name"}:              {13, 21},
		{".github/workflows/ci.yaml", "github.repository"}:        {20},
		{".github/workflows/ci.yaml", "env.ARTIFACT_DIR"}:         {25},
		{".github/actions/thing/action.yaml", "inputs.directory"}: {5},
	}, found)
}

func TestCompare(t *testing.T) {
	k := key{path: "w.yaml", expr: "env.X"}

	cases := map[string]struct {
		found     findings
		baseline  map[key]int
		wantAdded int
		wantStale int
	}{
		"matches baseline": {
			found:    findings{k: {1, 2}},
			baseline: map[key]int{k: 2},
		},
		"new expression": {
			found:     findings{k: {1}},
			baseline:  map[key]int{},
			wantAdded: 1,
		},
		"extra occurrence of baselined expression": {
			found:     findings{k: {1, 2}},
			baseline:  map[key]int{k: 1},
			wantAdded: 1,
		},
		"partially fixed": {
			found:     findings{k: {1}},
			baseline:  map[key]int{k: 2},
			wantStale: 1,
		},
		"fully fixed": {
			found:     findings{},
			baseline:  map[key]int{k: 1},
			wantStale: 1,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			added, stale := compare(tc.found, tc.baseline)
			assert.Len(t, added, tc.wantAdded)
			assert.Len(t, stale, tc.wantStale)
		})
	}
}
