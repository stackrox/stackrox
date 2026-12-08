package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildRequestBody(t *testing.T) {
	testCases := map[string]struct {
		jobName          string
		jobExecutionType JobExecutionType
		org              string
		repo             string
		baseRef          string
		baseSha          string
		expected         string
	}{
		"postsubmit request": {
			jobName:          "branch-ci-stackrox-stackrox-ros-ocp-4.19",
			jobExecutionType: JobExecutionTypePostsubmit,
			org:              "stackrox",
			repo:             "stackrox",
			baseRef:          "master",
			baseSha:          "994b4d2015000000000000000000000000000000",
			expected: `{
				"job_name": "branch-ci-stackrox-stackrox-ros-ocp-4.19",
				"job_execution_type": "2",
				"refs": {
					"org": "stackrox",
					"repo": "stackrox",
					"base_ref": "master",
					"base_sha": "994b4d2015000000000000000000000000000000"
				}
			}`,
		},
		"periodic request": {
			jobName:          "periodic-ci-stackrox-stackrox-ros-ocp-4.19-nightly",
			jobExecutionType: JobExecutionTypePeriodic,
			org:              "stackrox",
			repo:             "stackrox",
			baseRef:          "release-4.6",
			baseSha:          "8078b0e121000000000000000000000000000000",
			expected: `{
				"job_name": "periodic-ci-stackrox-stackrox-ros-ocp-4.19-nightly",
				"job_execution_type": "1",
				"refs": {
					"org": "stackrox",
					"repo": "stackrox",
					"base_ref": "release-4.6",
					"base_sha": "8078b0e121000000000000000000000000000000"
				}
			}`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			data := buildRequestBody(tc.jobName, tc.jobExecutionType, tc.org, tc.repo, tc.baseRef, tc.baseSha)
			require.JSONEq(t, tc.expected, string(data))
		})
	}
}

func TestJobExecutionTypeString(t *testing.T) {
	testCases := map[JobExecutionType]string{
		JobExecutionTypePeriodic:   "1",
		JobExecutionTypePostsubmit: "2",
	}

	for jobExecutionType, expected := range testCases {
		assert.Equal(t, expected, jobExecutionType.String())
	}
}
