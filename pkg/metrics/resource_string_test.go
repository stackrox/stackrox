package metrics

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResourceString(t *testing.T) {
	cases := map[Resource]string{
		Alert:                                "Alert",
		ComplianceOperatorCheckResultV2:      "ComplianceOperatorCheckResultV2",
		ComplianceOperatorInfo:               "ComplianceOperatorInfo",
		ComplianceOperatorProfileV2:          "ComplianceOperatorProfileV2",
		ComplianceOperatorRemediationV2:      "ComplianceOperatorRemediationV2",
		ComplianceOperatorRuleV2:             "ComplianceOperatorRuleV2",
		ComplianceOperatorScanSettingBinding: "ComplianceOperatorScanSettingBinding",
		ComplianceOperatorScanV2:             "ComplianceOperatorScanV2",
		ComplianceOperatorSuiteV2:            "ComplianceOperatorSuiteV2",
		Deployment:                           "Deployment",
		DeploymentReprocess:                  "DeploymentReprocess",
		Image:                                "Image",
		ImageIntegration:                     "ImageIntegration",
		Namespace:                            "Namespace",
		NetworkPolicy:                        "NetworkPolicy",
		Node:                                 "Node",
		NodeIndex:                            "NodeIndex",
		NodeInventory:                        "NodeInventory",
		PermissionSet:                        "PermissionSet",
		Pod:                                  "Pod",
		ProcessIndicator:                     "ProcessIndicator",
		ProcessListeningOnPort:               "ProcessListeningOnPort",
		ProviderMetadata:                     "ProviderMetadata",
		Role:                                 "Role",
		RoleBinding:                          "RoleBinding",
		Secret:                               "Secret",
		ServiceAccount:                       "ServiceAccount",
		VirtualMachine:                       "VirtualMachine",
		VirtualMachineIndex:                  "VirtualMachineIndex",
		// Out-of-range values must fall back to the generic representation.
		-1:                             "Resource(-1)",
		Resource(len(_Resource_index)): fmt.Sprintf("Resource(%d)", len(_Resource_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
