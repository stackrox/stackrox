package metrics

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOpString(t *testing.T) {
	cases := map[Op]string{
		Add:                           "Add",
		AddMany:                       "AddMany",
		Count:                         "Count",
		Dedupe:                        "Dedupe",
		Dropped:                       "Dropped",
		Exists:                        "Exists",
		Get:                           "Get",
		GetAll:                        "GetAll",
		GetByQuery:                    "GetByQuery",
		GetExternalFlowsForDeployment: "GetExternalFlowsForDeployment",
		GetFlowsForDeployment:         "GetFlowsForDeployment",
		GetGrouped:                    "GetGrouped",
		GetMany:                       "GetMany",
		GetProcessListeningOnPort:     "GetProcessListeningOnPort",
		List:                          "List",
		Prune:                         "Prune",
		Remove:                        "Remove",
		RemoveFlowsByDeployment:       "RemoveFlowsByDeployment",
		RemoveMany:                    "RemoveMany",
		Rename:                        "Rename",
		Reset:                         "Reset",
		Search:                        "Search",
		Sync:                          "Sync",
		Unset:                         "Unset",
		Update:                        "Update",
		UpdateMany:                    "UpdateMany",
		Upsert:                        "Upsert",
		UpsertAll:                     "UpsertAll",
		Walk:                          "Walk",
		WalkByQuery:                   "WalkByQuery",
		WalkMetadataByQuery:           "WalkMetadataByQuery",
		// Out-of-range values must fall back to the generic representation.
		-1:                 "Op(-1)",
		Op(len(_Op_index)): fmt.Sprintf("Op(%d)", len(_Op_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
