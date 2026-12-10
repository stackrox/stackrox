// kuttl-template renders kuttl *.gotmpl.yaml step files exactly the way
// `kuttl test` renders them, so that tooling can inspect the rendered result
// (e.g. scripts/validate-crs.sh validating custom resources contained in
// templated step files).
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"text/template"

	"github.com/Masterminds/sprig/v3"
	"gopkg.in/yaml.v3"
)

// env mirrors the template context kuttl exposes to *.gotmpl.yaml files
// (kuttl internal/template/env.go). Please keep in sync.
type env struct {
	// Namespace is the name of the (per-test-case) namespace of the test run.
	Namespace string
	// Vars contains the variables passed via kuttl's --template-var flag.
	Vars map[string]any
}

type varFlag []string

func (v *varFlag) String() string { return "" }

func (v *varFlag) Set(value string) error {
	*v = append(*v, value)
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	namespace := flag.String("namespace", "kuttl-template", "value exposed to the template as {{ .Namespace }}")
	vars := &varFlag{}
	flag.Var(vars, "var", "template variable in key=value format (repeatable); the value is parsed as YAML, like kuttl's --template-var")
	flag.Parse()

	if flag.NArg() != 1 {
		return fmt.Errorf("expected exactly one template file argument, got %d", flag.NArg())
	}
	fileName := flag.Args()[0]

	varsMap := map[string]any{}
	for _, v := range *vars {
		var key, rawValue string
		for i := 0; i < len(v); i++ {
			if v[i] == '=' {
				key, rawValue = v[:i], v[i+1:]
				break
			}
		}
		if key == "" {
			return fmt.Errorf("invalid --var %q, expected key=value", v)
		}
		if _, ok := varsMap[key]; ok {
			return fmt.Errorf("duplicate --var %q", key)
		}
		var parsed any
		if err := yaml.Unmarshal([]byte(rawValue), &parsed); err != nil {
			return fmt.Errorf("failed to parse value of --var %q as YAML: %w", v, err)
		}
		varsMap[key] = parsed
	}

	tpl, err := template.New(filepath.Base(fileName)).Funcs(sprig.FuncMap()).ParseFiles(fileName)
	if err != nil {
		return fmt.Errorf("failed to parse text/template file %q: %w", fileName, err)
	}
	if err := tpl.Execute(os.Stdout, env{Namespace: *namespace, Vars: varsMap}); err != nil {
		return fmt.Errorf("failed to render text/template from file %q: %w", fileName, err)
	}
	return nil
}
