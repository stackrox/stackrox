package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/go-retryablehttp"
)

const (
	devBundleURL = "https://definitions.stackrox.io/v4/vulnerability-bundles/dev/vulnerabilities.zip"
	minZIPTime   = 315532800  // 1980-01-01 00:00:00 UTC.
	maxZIPTime   = 4354819198 // 2107-12-31 23:59:58 UTC.
)

func main() {
	checkReproducible := flag.Bool("check-reproducible", false, "generate twice and compare archive checksums")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "Unexpected argument %q\n", flag.Arg(0))
		os.Exit(2)
	}
	if err := run(context.Background(), *checkReproducible); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, checkReproducible bool) error {
	output := os.Getenv("CI_MINIMAL_OUTPUT_PATH")
	if output == "" {
		return fmt.Errorf("set CI_MINIMAL_OUTPUT_PATH to the destination ZIP path")
	}
	source := os.Getenv("SOURCE_BUNDLE_ZIP")
	if source == "" {
		temporary, err := os.MkdirTemp("", "scanner-ci-source-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(temporary)
		source = filepath.Join(temporary, "vulnerabilities.zip")
	}
	if err := requireDistinctArchives(source, output); err != nil {
		return err
	}
	config, err := loadSelection()
	if err != nil {
		return err
	}
	expectedDigest := os.Getenv("SOURCE_BUNDLE_SHA256")
	input, info, err := openSource(ctx, source, os.Getenv("SOURCE_BUNDLE_URL"), expectedDigest)
	if err != nil {
		return err
	}
	defer input.Close()
	revision, err := archiveRevision(info.ModTime(), os.Getenv("CI_MINIMAL_PREVIOUS_MEMBER_REVISION"))
	if err != nil {
		return err
	}
	archive, err := zip.NewReader(input, info.Size())
	if err != nil {
		return fmt.Errorf("open source archive: %w", err)
	}
	outputDir := filepath.Dir(output)
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return err
	}
	staged, err := stageArchive(ctx, archive, outputDir, revision, config)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	digest, err := archiveChecksum(staged)
	if err != nil {
		return err
	}
	if checkReproducible {
		repeated, err := stageArchive(ctx, archive, outputDir, revision, config)
		if err != nil {
			return err
		}
		defer os.Remove(repeated)
		repeatedDigest, err := archiveChecksum(repeated)
		if err != nil {
			return err
		}
		if digest != repeatedDigest {
			return fmt.Errorf("archive reproducibility check failed: %s != %s", digest, repeatedDigest)
		}
		fmt.Printf("Reproducibility check passed: %s\n", digest)
	}
	if err := validateBundle(ctx, staged, config); err != nil {
		return fmt.Errorf("validate generated archive: %w", err)
	}
	if err := os.Rename(staged, output); err != nil {
		return fmt.Errorf("replace output archive: %w", err)
	}
	fmt.Printf("Generated CI-minimal bundle: %s (%s)\n", digest, output)
	return nil
}

func stageArchive(ctx context.Context, source *zip.Reader, dir string, revision time.Time, config selectionConfig) (string, error) {
	file, err := os.CreateTemp(dir, ".vulnerabilities.zip.*")
	if err != nil {
		return "", err
	}
	name := file.Name()
	buildErr := buildBundle(ctx, source, file, revision, config)
	closeErr := file.Close()
	if buildErr != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("generate archive: %w", buildErr)
	}
	if closeErr != nil {
		_ = os.Remove(name)
		return "", closeErr
	}
	return name, nil
}

func requireDistinctArchives(source, output string) error {
	sourcePath, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	outputPath, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	if sourceDir, err := filepath.EvalSymlinks(filepath.Dir(sourcePath)); err == nil {
		sourcePath = filepath.Join(sourceDir, filepath.Base(sourcePath))
	}
	if outputDir, err := filepath.EvalSymlinks(filepath.Dir(outputPath)); err == nil {
		outputPath = filepath.Join(outputDir, filepath.Base(outputPath))
	}
	same := sourcePath == outputPath
	if inputInfo, err := os.Stat(source); err == nil {
		if outputInfo, err := os.Stat(output); err == nil {
			same = same || os.SameFile(inputInfo, outputInfo)
		}
	}
	if same {
		return fmt.Errorf("source and output ZIP paths must differ")
	}
	return nil
}

func openSource(ctx context.Context, path, url, expectedDigest string) (*os.File, os.FileInfo, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) || (err == nil && info.Mode().IsRegular() && info.Size() == 0) {
		if url == "" {
			url = devBundleURL
		}
		if err := downloadSource(ctx, path, url, expectedDigest); err != nil {
			return nil, nil, err
		}
	} else if err != nil {
		return nil, nil, err
	} else if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("source archive is not a regular file: %s", path)
	}

	input, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err = input.Stat()
	if err == nil && info.Size() == 0 {
		err = fmt.Errorf("source archive is empty: %s", path)
	}
	if err == nil {
		err = verifySourceChecksum(io.NewSectionReader(input, 0, info.Size()), expectedDigest)
	}
	if err != nil {
		_ = input.Close()
		return nil, nil, err
	}
	return input, info, nil
}

func downloadSource(ctx context.Context, path, url, expectedDigest string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	staged, err := os.CreateTemp(dir, ".source-bundle.zip.*")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	defer staged.Close()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.RegisterProtocol("file", http.NewFileTransport(http.Dir("/")))
	defer transport.CloseIdleConnections()
	client := retryablehttp.NewClient()
	client.RetryMax = 3
	client.Logger = nil
	client.HTTPClient = &http.Client{Timeout: 15 * time.Minute, Transport: transport}
	response, err := client.StandardClient().Do(request)
	if err != nil {
		return fmt.Errorf("download source archive: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download source archive: HTTP %s", response.Status)
	}

	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(staged, hash), response.Body)
	if err != nil {
		return fmt.Errorf("read source archive: %w", err)
	}
	if written == 0 {
		return fmt.Errorf("downloaded source archive is empty")
	}
	if err := checkSourceDigest(fmt.Sprintf("%x", hash.Sum(nil)), expectedDigest); err != nil {
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	if modified, err := http.ParseTime(response.Header.Get("Last-Modified")); err == nil {
		if err := os.Chtimes(staged.Name(), modified, modified); err != nil {
			return err
		}
	}
	return os.Rename(staged.Name(), path)
}

func archiveRevision(modified time.Time, previousValue string) (time.Time, error) {
	previous := int64(0)
	if previousValue != "" {
		parsed, err := strconv.ParseInt(previousValue, 10, 64)
		if err != nil || parsed < 0 || parsed > maxZIPTime {
			return time.Time{}, fmt.Errorf("invalid previous bundle member revision: %q", previousValue)
		}
		previous = parsed
	}
	revision := max(modified.Unix(), previous+2)
	// ZIP DOS timestamps only represent even seconds.
	revision += revision % 2
	if revision < minZIPTime || revision > maxZIPTime {
		return time.Time{}, fmt.Errorf("bundle member revision is out of range for ZIP: %d", revision)
	}
	return time.Unix(revision, 0).UTC(), nil
}

func verifySourceChecksum(input io.Reader, expected string) error {
	if expected == "" {
		return nil
	}
	actual, err := checksum(input)
	if err != nil {
		return err
	}
	return checkSourceDigest(actual, expected)
}

func checkSourceDigest(actual, expected string) error {
	if expected != "" && !strings.EqualFold(actual, expected) {
		return fmt.Errorf("source SHA256 mismatch: expected %s, got %s", expected, actual)
	}
	return nil
}

func archiveChecksum(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return checksum(file)
}

func checksum(input io.Reader) (string, error) {
	hash := sha256.New()
	if _, err := io.Copy(hash, input); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}
