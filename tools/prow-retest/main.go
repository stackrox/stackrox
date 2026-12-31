package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// The app.ci cluster of the OpenShift CI infrastructure and its Gangway
// service, which exposes the REST API for triggering Prow jobs:
// https://docs.ci.openshift.org/how-tos/triggering-prowjobs-via-rest/
const (
	appCIServerHost = "master.ci.devcluster.openshift.com"
	appCIServer     = "https://api." + appCIServerHost + ":6443"
	prowUrl         = "https://gangway-ci.apps." + appCIServerHost + "/v1/executions"
	deckUrl         = "https://prow.ci.openshift.org"
	resultsBucket   = "test-platform-results-public"
)

// CreateJobExecutionRequest mirrors the message of the same name in
// https://github.com/kubernetes-sigs/prow/blob/main/pkg/gangway/gangway.proto,
// minus the fields this tool does not need (e.g. pod_spec_options).
type CreateJobExecutionRequest struct {
	JobName          string `json:"job_name"`
	JobExecutionType string `json:"job_execution_type"`
	Refs             *Refs  `json:"refs,omitempty"`
}

// Refs mirrors the Refs message in gangway.proto.
type Refs struct {
	Org     string `json:"org"`
	Repo    string `json:"repo"`
	BaseRef string `json:"base_ref"`
	BaseSha string `json:"base_sha"`
}

// The Gangway REST API expects the numeric proto enum value, sent as a string
// (e.g. "1" for periodic, "2" for postsubmit).
type JobExecutionType int

const (
	JobExecutionTypePeriodic JobExecutionType = iota + 1
	JobExecutionTypePostsubmit
)

func (j JobExecutionType) String() string {
	return strconv.Itoa(int(j))
}

// ProwJob mirrors the fields of interest in the ProwJob object that Prow
// stores as the prowjob.json artifact next to each job run's logs.
type ProwJob struct {
	Spec struct {
		Job  string `json:"job"`
		Type string `json:"type"`
		Refs *Refs  `json:"refs"`
	} `json:"spec"`
}

func main() {
	var jobName string
	var org string
	var repo string
	var baseRef string
	var baseSha string
	var jobURL string
	var kubeconfigPath string

	flag.StringVar(&jobName, "job-name", "", "The name of the job to re-run")
	flag.StringVar(&org, "org", "stackrox", "The org of the job to re-run")
	flag.StringVar(&repo, "repo", "stackrox", "The repo of the job to re-run")
	flag.StringVar(&baseRef, "base-ref", "", "The base ref of the job to re-run")
	flag.StringVar(&baseSha, "base-sha", "", "The base sha of the job to re-run (40 characters long)")
	flag.StringVar(&jobURL, "job-url", "", "View URL of a specific job run to re-run; derives the job name, execution type and refs from the run")
	flag.StringVar(&kubeconfigPath, "kubeconfig", "", "Path to the kubeconfig file to use for oc commands (precedence: KUBECONFIG env var, this flag, or a temporary kubeconfig with an interactive login)")
	flag.Parse()

	var jobExecutionType JobExecutionType
	var refs *Refs

	if jobURL != "" {
		var err error
		jobName, jobExecutionType, refs, err = jobFromURL(jobURL)
		if err != nil {
			log.Fatalf("Failed to resolve job from URL: %v", err)
		}
	} else {
		if jobName == "" || baseRef == "" || baseSha == "" {
			flag.PrintDefaults()
			log.Fatalf("Missing required flags")
		}
		if len(baseSha) != 40 {
			log.Fatalf("Base SHA must be 40 characters long")
		}
		jobExecutionType = JobExecutionTypePostsubmit
		refs = &Refs{Org: org, Repo: repo, BaseRef: baseRef, BaseSha: baseSha}
	}

	kubeconfigArgs, tempKubeconfigPath, err := resolveKubeconfig(kubeconfigPath)
	if err != nil {
		log.Fatalf("Failed to resolve kubeconfig: %v", err)
	}
	if tempKubeconfigPath != "" {
		login(kubeconfigArgs)
	}
	token := getToken(kubeconfigArgs)
	if tempKubeconfigPath != "" {
		if err := os.Remove(tempKubeconfigPath); err != nil {
			log.Printf("Failed to remove temporary kubeconfig %s: %v", tempKubeconfigPath, err)
		}
	}

	if refs != nil {
		log.Printf("Retriggering job: %s (%s/%s @ %s (%s))", jobName, refs.Org, refs.Repo, refs.BaseSha, refs.BaseRef)
	} else {
		log.Printf("Retriggering job: %s", jobName)
	}

	requestBody := buildRequestBody(jobName, jobExecutionType, refs)
	executionID := postRequest(requestBody, token)

	buildID, err := fetchBuildID(executionID)
	if err != nil {
		log.Printf("Failed to fetch build ID: %v", err)
	} else if buildID == "" {
		log.Printf("Job has not started yet, no build ID assigned")
	}
	successURL := jobHistoryUrl(jobName)
	if buildID != "" {
		successURL = jobViewUrl(jobName, buildID)
	}
	log.Printf("Successfully retriggered job: %s", successURL)
}

// fetchBuildID reads the prow.k8s.io/build-id label of the execution's ProwJob
// from the deck. The label is assigned when the job starts, which can lag
// behind the gangway response for queued jobs; by design, the tool does not
// wait for it.
func fetchBuildID(executionID string) (string, error) {
	url := prowJobUrl(executionID)
	resp, err := httpClient.Get(url)
	if err != nil {
		return "", fmt.Errorf("failed to fetch %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("failed to fetch %s: %s", url, resp.Status)
	}
	return parseBuildID(resp.Body)
}

// parseBuildID decodes the ProwJob YAML that the deck serves for a single
// execution.
func parseBuildID(r io.Reader) (string, error) {
	var pj struct {
		Metadata struct {
			Labels map[string]string `yaml:"labels"`
		} `yaml:"metadata"`
	}
	if err := yaml.NewDecoder(r).Decode(&pj); err != nil {
		return "", fmt.Errorf("failed to decode ProwJob: %w", err)
	}
	return pj.Metadata.Labels["prow.k8s.io/build-id"], nil
}

func prowJobUrl(executionID string) string {
	return fmt.Sprintf("%s/prowjob?prowjob=%s", deckUrl, executionID)
}

func jobViewUrl(jobName, buildID string) string {
	return fmt.Sprintf("%s/view/gs/%s/logs/%s/%s", deckUrl, resultsBucket, jobName, buildID)
}

func jobHistoryUrl(jobName string) string {
	return fmt.Sprintf("%s/job-history/gs/%s/logs/%s", deckUrl, resultsBucket, jobName)
}

// jobFromURL derives the job name, execution type and refs to re-run a job
// from the view URL of one of its runs.
func jobFromURL(rawURL string) (string, JobExecutionType, *Refs, error) {
	bucket, jobName, buildID, err := parseJobURL(rawURL)
	if err != nil {
		return "", 0, nil, err
	}
	job, err := fetchProwJob(bucket, jobName, buildID)
	if err != nil {
		return "", 0, nil, err
	}
	switch job.Spec.Type {
	case "periodic":
		return job.Spec.Job, JobExecutionTypePeriodic, nil, nil
	case "postsubmit":
		if job.Spec.Refs == nil {
			return "", 0, nil, fmt.Errorf("postsubmit job %s has no refs", job.Spec.Job)
		}
		return job.Spec.Job, JobExecutionTypePostsubmit, job.Spec.Refs, nil
	case "presubmit":
		return "", 0, nil, fmt.Errorf("not implemented, use /retest comments")
	default:
		return "", 0, nil, fmt.Errorf("unsupported job type %q", job.Spec.Type)
	}
}

var jobURLPathRegex = regexp.MustCompile(`^/view/gs/([^/]+)/logs/([^/]+)/([0-9]+)$`)

func parseJobURL(rawURL string) (string, string, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid URL: %w", err)
	}
	if strings.HasPrefix(u.Path, "/job-history/") {
		return "", "", "", fmt.Errorf("job history URLs do not identify a specific run, use the view URL of the run to retest")
	}
	m := jobURLPathRegex.FindStringSubmatch(u.Path)
	if m == nil {
		return "", "", "", fmt.Errorf("expected a view URL like https://prow.ci.openshift.org/view/gs/<bucket>/logs/<job name>/<build ID>")
	}
	return m[1], m[2], m[3], nil
}

// httpClient bounds every HTTP request, so a stalled response cannot hang the
// CLI — in particular after the job has already been submitted.
var httpClient = &http.Client{Timeout: 10 * time.Second}

func fetchProwJob(bucket, jobName, buildID string) (*ProwJob, error) {
	artifactURL := fmt.Sprintf("https://storage.googleapis.com/%s/logs/%s/%s/prowjob.json", bucket, jobName, buildID)
	resp, err := httpClient.Get(artifactURL)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch %s: %w", artifactURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to fetch %s: %s", artifactURL, resp.Status)
	}
	var job ProwJob
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		return nil, fmt.Errorf("failed to decode %s: %w", artifactURL, err)
	}
	return &job, nil
}

// resolveKubeconfig determines the kubeconfig to use for oc commands, in order
// of preference: the KUBECONFIG environment variable, the --kubeconfig flag,
// or (for neither) a temporary file populated by an interactive login. The
// KUBECONFIG case needs no arguments, as oc honors the variable by itself.
func resolveKubeconfig(kubeconfigPath string) ([]string, string, error) {
	if kubeconfigEnv := os.Getenv("KUBECONFIG"); kubeconfigEnv != "" {
		log.Printf("Using kubeconfig from KUBECONFIG env var: %s", kubeconfigEnv)
		return nil, "", nil
	}
	if kubeconfigPath != "" {
		kubeconfigPath = resolveInvocationPath(kubeconfigPath)
		log.Printf("Using kubeconfig from --kubeconfig flag: %s", kubeconfigPath)
		return []string{"--kubeconfig", kubeconfigPath}, "", nil
	}
	file, err := os.CreateTemp("", "prow-retest-kubeconfig-")
	if err != nil {
		return nil, "", fmt.Errorf("failed to create temporary kubeconfig: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, "", fmt.Errorf("failed to close temporary kubeconfig: %w", err)
	}
	path := file.Name()
	log.Printf("Using temporary kubeconfig: %s", path)
	return []string{"--kubeconfig", path}, path, nil
}

// resolveInvocationPath resolves a relative path against the invocation
// directory instead of the process working directory, which differs when the
// tool is started via `go run -C <dir>` ($PWD still points to the invocation
// directory in that case).
func resolveInvocationPath(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if pwd := os.Getenv("PWD"); pwd != "" {
		return filepath.Join(pwd, path)
	}
	return path
}

func login(kubeconfigArgs []string) {
	log.Printf("This will run: oc login --server=%s --web", appCIServer)
	fmt.Print("A browser will open for you to complete the login. Continue? [y/n] ")
	reader := bufio.NewReader(os.Stdin)
	answer, _ := reader.ReadString('\n')
	answer = strings.TrimSpace(strings.ToLower(answer))
	if answer != "" && answer != "y" && answer != "yes" {
		log.Fatalf("Login cancelled by user")
	}
	if err := ocRun(kubeconfigArgs, "login", "--server="+appCIServer, "--web"); err != nil {
		log.Fatalf("Failed to login: %v", err)
	}
}

func getToken(kubeconfigArgs []string) string {
	token, err := ocOutput(kubeconfigArgs, "whoami", "-t")
	if err != nil {
		log.Fatalf("Failed to get token via `oc whoami -t` (not logged in? run `oc login --server=%s --web` first): %v", appCIServer, err)
	}
	return token
}

func buildRequestBody(jobName string, jobExecutionType JobExecutionType, refs *Refs) []byte {
	body := CreateJobExecutionRequest{
		JobName:          jobName,
		JobExecutionType: jobExecutionType.String(),
		Refs:             refs,
	}

	data, err := json.Marshal(body)
	if err != nil {
		log.Fatalf("Failed to marshal request: %v", err)
	}
	return data
}

// postRequest triggers the job execution and returns its ID (the ProwJob name),
// which the Prow deck accepts for lookups.
func postRequest(requestBody []byte, token string) string {
	req, err := http.NewRequest("POST", prowUrl, bytes.NewBuffer(requestBody))
	if err != nil {
		log.Fatalf("Failed to create request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		log.Fatalf("Failed to post request: %v", err)
	}

	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Printf("Failed to read response body: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		log.Fatalf("Failed to post request: %v. Response body: %s", resp.Status, string(body))
	}
	var execution struct {
		Id string `json:"id"`
	}
	if err := json.Unmarshal(body, &execution); err != nil {
		log.Fatalf("Failed to parse response: %v", err)
	}
	return execution.Id
}

func ocRun(kubeconfigArgs []string, args ...string) error {
	cmd := exec.Command("oc", slices.Concat(kubeconfigArgs, args)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func ocOutput(kubeconfigArgs []string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("oc", slices.Concat(kubeconfigArgs, args)...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		return "", fmt.Errorf("%w\nstdout: %s\nstderr: %s", err,
			strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}
