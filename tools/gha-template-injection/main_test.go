package main

import (
	"bytes"
	"os"
	"path/filepath"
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

func TestScanInvalidYAML(t *testing.T) {
	fsys := fstest.MapFS{
		".github/workflows/bad.yaml": {Data: []byte("jobs: [unclosed")},
	}
	_, err := scan(fsys)
	assert.ErrorContains(t, err, "parsing .github/workflows/bad.yaml")
}

func TestBaselineRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "baseline.json")
	found := findings{
		{"a.yaml", "x && y"}: {1, 4},
		{"b.yaml", "env.Z"}:  {7},
	}
	require.NoError(t, writeBaseline(path, found))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"x && y": 2`, "HTML escaping must be disabled")

	baseline, err := readBaseline(path)
	require.NoError(t, err)
	assert.Equal(t, map[key]int{
		{"a.yaml", "x && y"}: 2,
		{"b.yaml", "env.Z"}:  1,
	}, baseline)
}

func TestReadBaselineErrors(t *testing.T) {
	dir := t.TempDir()

	_, err := readBaseline(filepath.Join(dir, "missing.json"))
	assert.ErrorContains(t, err, updateCommand)

	invalid := filepath.Join(dir, "invalid.json")
	require.NoError(t, os.WriteFile(invalid, []byte("not json"), 0o644))
	_, err = readBaseline(invalid)
	assert.ErrorContains(t, err, "parsing baseline")
}

func TestWriteBaselineError(t *testing.T) {
	err := writeBaseline(filepath.Join(t.TempDir(), "no-such-dir", "baseline.json"), findings{})
	assert.ErrorContains(t, err, "writing baseline")
}

func TestRun(t *testing.T) {
	const baselineRel = ".github/template-injection-baseline.json"
	newRepo := func(t *testing.T) string {
		root := t.TempDir()
		dir := filepath.Join(root, ".github", "workflows")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "ci.yaml"), []byte(workflow), 0o644))
		return root
	}
	runIn := func(root string, extra ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := run(append([]string{"-root", root}, extra...), &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}

	t.Run("bad flag", func(t *testing.T) {
		code, _, _ := runIn(t.TempDir(), "-no-such-flag")
		assert.Equal(t, 2, code)
	})

	t.Run("invalid workflow", func(t *testing.T) {
		root := newRepo(t)
		bad := filepath.Join(root, ".github", "workflows", "bad.yaml")
		require.NoError(t, os.WriteFile(bad, []byte("jobs: [unclosed"), 0o644))
		code, _, stderr := runIn(root)
		assert.Equal(t, 2, code)
		assert.Contains(t, stderr, "parsing")
	})

	t.Run("missing baseline", func(t *testing.T) {
		code, _, stderr := runIn(newRepo(t))
		assert.Equal(t, 2, code)
		assert.Contains(t, stderr, updateCommand)
	})

	t.Run("update baseline fails", func(t *testing.T) {
		code, _, stderr := runIn(newRepo(t), "-update-baseline", "-baseline", "no-such-dir/b.json")
		assert.Equal(t, 2, code)
		assert.Contains(t, stderr, "writing baseline")
	})

	t.Run("update then check passes", func(t *testing.T) {
		root := newRepo(t)
		code, stdout, _ := runIn(root, "-update-baseline")
		assert.Equal(t, 0, code)
		assert.Contains(t, stdout, "Wrote 4 findings")

		code, _, stderr := runIn(root)
		assert.Equal(t, 0, code)
		assert.Empty(t, stderr)
	})

	t.Run("added splice fails", func(t *testing.T) {
		root := newRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, baselineRel), []byte("{}"), 0o644))
		code, _, stderr := runIn(root)
		assert.Equal(t, 1, code)
		assert.Contains(t, stderr, ".github/workflows/ci.yaml:13,21: '${{ matrix.name }}' is spliced into a run step")
		assert.Contains(t, stderr, "Pass the value through `env:`")
		assert.NotContains(t, stderr, updateCommand)
	})

	t.Run("stale baseline fails", func(t *testing.T) {
		root := newRepo(t)
		require.Equal(t, 0, run([]string{"-root", root, "-update-baseline"}, &bytes.Buffer{}, &bytes.Buffer{}))
		require.NoError(t, os.Remove(filepath.Join(root, ".github", "workflows", "ci.yaml")))
		code, _, stderr := runIn(root)
		assert.Equal(t, 1, code)
		assert.Contains(t, stderr, "was removed 2 time(s) but is still in the baseline")
		assert.Contains(t, stderr, updateCommand)
		assert.NotContains(t, stderr, "Pass the value through")
	})
}
