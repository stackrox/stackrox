package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildRequestBody(t *testing.T) {
	testCases := map[string]struct {
		jobName          string
		jobExecutionType JobExecutionType
		refs             *Refs
		expected         string
	}{
		"postsubmit request": {
			jobName:          "branch-ci-stackrox-stackrox-ros-ocp-4.19",
			jobExecutionType: JobExecutionTypePostsubmit,
			refs: &Refs{
				Org:     "stackrox",
				Repo:    "stackrox",
				BaseRef: "master",
				BaseSha: "994b4d2015000000000000000000000000000000",
			},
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
		"periodic request without refs": {
			jobName:          "periodic-ci-stackrox-stackrox-ros-ocp-4.19-nightly",
			jobExecutionType: JobExecutionTypePeriodic,
			expected: `{
				"job_name": "periodic-ci-stackrox-stackrox-ros-ocp-4.19-nightly",
				"job_execution_type": "1"
			}`,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			data := buildRequestBody(tc.jobName, tc.jobExecutionType, tc.refs)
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

func TestParseBuildID(t *testing.T) {
	testCases := map[string]struct {
		yaml     string
		expected string
	}{
		"build ID label": {
			yaml: "metadata:\n" +
				"  labels:\n" +
				"    prow.k8s.io/build-id: \"2130253101100175360\"\n" +
				"    prow.k8s.io/job: some-job\n",
			expected: "2130253101100175360",
		},
		"job not started yet": {
			yaml: "metadata:\n" +
				"  labels:\n" +
				"    prow.k8s.io/job: some-job\n",
			expected: "",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			buildID, err := parseBuildID(strings.NewReader(tc.yaml))
			require.NoError(t, err)
			assert.Equal(t, tc.expected, buildID)
		})
	}
}

func TestParseJobURL(t *testing.T) {
	testCases := map[string]struct {
		url            string
		expectedBucket string
		expectedJob    string
		expectedBuild  string
		expectError    bool
	}{
		"view URL": {
			url:            "https://prow.ci.openshift.org/view/gs/test-platform-results-public/logs/branch-ci-stackrox-stackrox-master-merge-gke-nongroovy-compatibility-tests/2130253101100175360",
			expectedBucket: "test-platform-results-public",
			expectedJob:    "branch-ci-stackrox-stackrox-master-merge-gke-nongroovy-compatibility-tests",
			expectedBuild:  "2130253101100175360",
		},
		"job history URL": {
			url:         "https://prow.ci.openshift.org/job-history/gs/test-platform-results-public/logs/some-job",
			expectError: true,
		},
		"view URL without build ID": {
			url:         "https://prow.ci.openshift.org/view/gs/test-platform-results-public/logs/some-job",
			expectError: true,
		},
		"non-Prow URL": {
			url:         "https://example.com/some/path",
			expectError: true,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			bucket, jobName, buildID, err := parseJobURL(tc.url)
			if tc.expectError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expectedBucket, bucket)
			assert.Equal(t, tc.expectedJob, jobName)
			assert.Equal(t, tc.expectedBuild, buildID)
		})
	}
}
