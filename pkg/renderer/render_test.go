package renderer

import (
	"testing"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/images/defaults"
	"github.com/stackrox/rox/pkg/images/defaults/testutils"
	"github.com/stackrox/rox/pkg/k8sutil"
	"github.com/stretchr/testify/assert"
)

func TestRenderTLSSecretsOnly(t *testing.T) {
	config := Config{
		SecretsByteMap: map[string][]byte{
			"ca.pem":                      []byte("CA"),
			"ca-key.pem":                  []byte("CAKey"),
			"cert.pem":                    []byte("CentralCert"),
			"key.pem":                     []byte("CentralKey"),
			"scanner-v4-indexer-cert.pem": []byte("ScannerV4IndexerCert"),
			"scanner-v4-indexer-key.pem":  []byte("ScannerV4IndexerKey"),
			"scanner-v4-matcher-cert.pem": []byte("ScannerV4MatcherCert"),
			"scanner-v4-matcher-key.pem":  []byte("ScannerV4MatcherKey"),
			"scanner-v4-db-cert.pem":      []byte("ScannerV4DBCert"),
			"scanner-v4-db-key.pem":       []byte("ScannerV4DBKey"),
			"jwt-key.pem":                 []byte("JWTKey"),
		},
		K8sConfig: &K8sConfig{
			DeploymentFormat: v1.DeploymentFormat_KUBECTL,
		},
	}

	testcases := []struct {
		name            string
		renderFunc      func(Config, defaults.ImageFlavor) ([]byte, error)
		numObjsExpected int
	}{
		{"central tls", RenderCentralTLSSecretOnly, 1},
		{"scanner v4 tls", RenderScannerV4TLSSecretOnly, 3},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			contents, err := tc.renderFunc(config, testutils.MakeImageFlavorForTest(t))
			assert.NoError(t, err)

			objs, err := k8sutil.UnstructuredFromYAMLMulti(string(contents))
			assert.NoError(t, err)

			assert.Len(t, objs, tc.numObjsExpected)
		})
	}
}
