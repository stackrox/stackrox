package normalize

import (
	"strings"

	"github.com/stackrox/rox/generated/internalapi/sensor"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/process/secrets"
)

func sanitizeString(s string) string {
	s = strings.ToValidUTF8(s, "")
	return strings.Trim(s, "\x00")
}

// Indicator sanitizes the indicator for UTF-8 storage and redacts secrets in
// process arguments. Call it before deriving the indicator ID so the ID is
// based on the redacted arguments.
func Indicator(indicator *storage.ProcessIndicator) {
	signal := indicator.GetSignal()
	if signal == nil {
		return
	}
	signal.ExecFilePath = sanitizeString(signal.GetExecFilePath())
	signal.Name = sanitizeString(signal.GetName())
	signal.Args = secrets.Mask(sanitizeString(signal.GetArgs()))
	for _, lineage := range signal.GetLineageInfo() {
		lineage.ParentExecFilePath = sanitizeString(lineage.GetParentExecFilePath())
	}
}

// NetworkEndpoint ensures that that endpoint will comply with UTF8 encoding
func NetworkEndpoint(endpoint *sensor.NetworkEndpoint) {
	originator := endpoint.GetOriginator()
	if originator == nil {
		return
	}
	originator.ProcessExecFilePath = sanitizeString(originator.GetProcessExecFilePath())
	originator.ProcessName = sanitizeString(originator.GetProcessName())
	originator.ProcessArgs = secrets.Mask(sanitizeString(originator.GetProcessArgs()))
}
