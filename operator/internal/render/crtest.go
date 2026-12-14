package render

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/operator/internal/tlsprofile"
	"github.com/stackrox/rox/pkg/crtest"
	"github.com/stackrox/rox/pkg/images/defaults"
)

// TestEnv is the operator environment that crtest tests can configure via their `env` section.
type TestEnv struct {
	// ProxyEnv are the proxy environment variables of the operator (e.g., `HTTPS_PROXY`).
	ProxyEnv map[string]string `json:"proxyEnv,omitempty"`
	// TLSProfile is the TLS profile of the operator.
	TLSProfile *tlsprofile.TLSProfile `json:"tlsProfile,omitempty"`
}

// NewCRTestRenderer returns a crtest renderer that renders CRs with the pipeline constructed by newPipeline.
func NewCRTestRenderer(newPipeline PipelineFactory, flavor defaults.ImageFlavor) crtest.Renderer {
	return crtest.RendererFunc(func(ctx context.Context, in crtest.RenderInput) (*crtest.RenderOutput, error) {
		env, err := parseTestEnv(in.Env)
		if err != nil {
			return nil, err
		}
		result, err := Render(ctx, newPipeline, in.CR, Options{
			Flavor:      flavor,
			KubeVersion: in.KubeVersion,
			APIVersions: in.APIVersions,
			Objects:     in.Objects,
			ProxyEnv:    env.ProxyEnv,
			TLSProfile:  env.TLSProfile,
		})
		if err != nil {
			return nil, err
		}
		return &crtest.RenderOutput{Objects: result.Objects, CR: result.CR}, nil
	})
}

func parseTestEnv(raw map[string]interface{}) (*TestEnv, error) {
	env := &TestEnv{}
	if len(raw) == 0 {
		return env, nil
	}
	envJSON, err := json.Marshal(raw)
	if err != nil {
		return nil, errors.Wrap(err, "marshaling test env")
	}
	dec := json.NewDecoder(strings.NewReader(string(envJSON)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(env); err != nil {
		return nil, errors.Wrap(err, "parsing test env")
	}
	return env, nil
}
