package normalize

import (
	"testing"

	"github.com/stackrox/rox/generated/internalapi/sensor"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/process/secrets"
	"github.com/stretchr/testify/assert"
)

func TestIndicatorMasksProcessSecrets(t *testing.T) {
	indicator := &storage.ProcessIndicator{
		Signal: &storage.ProcessSignal{
			Name:         "mysql\x00",
			ExecFilePath: "/usr/bin/mysql",
			Args:         "mysql --password=secret123",
		},
	}

	Indicator(indicator)

	assert.Equal(t, "mysql", indicator.GetSignal().GetName())
	assert.Equal(t, "/usr/bin/mysql", indicator.GetSignal().GetExecFilePath())
	assert.Equal(t, "mysql --password="+secrets.RedactedValue, indicator.GetSignal().GetArgs())
}

func TestNetworkEndpointMasksProcessSecrets(t *testing.T) {
	endpoint := &sensor.NetworkEndpoint{
		Originator: &storage.NetworkProcessUniqueKey{
			ProcessName:         "curl",
			ProcessExecFilePath: "/usr/bin/curl",
			ProcessArgs:         "curl -u alice:s3cret https://example.com",
		},
	}

	NetworkEndpoint(endpoint)

	assert.Equal(t, "curl -u alice:"+secrets.RedactedValue+" https://example.com", endpoint.GetOriginator().GetProcessArgs())
}
