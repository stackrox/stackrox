//go:build tools

package tools

// This file declares dependencies on tool for `go mod` purposes.
// See https://github.com/golang/go/wiki/Modules#how-can-i-track-tool-dependencies-for-a-module
// for an explanation of the approach.

import (
	// Tool dependencies, not used anywhere in the code.
	_ "github.com/jstemmer/go-junit-report/v2"
	_ "github.com/stackrox/image-prefetcher/deploy"
	_ "github.com/stackrox/prometheus-metric-parser"
	_ "sigs.k8s.io/cloud-provider-kind"
)
