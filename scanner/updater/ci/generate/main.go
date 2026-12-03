package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/stackrox/rox/pkg/utils"
)

const devBundleURL = "https://definitions.stackrox.io/v4/vulnerability-bundles/dev/vulnerabilities.zip"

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
		return errors.New("set CI_MINIMAL_OUTPUT_PATH to the destination ZIP path")
	}
	source := os.Getenv("SOURCE_BUNDLE_ZIP")
	if source == "" {
		temporary, err := os.MkdirTemp("", "scanner-ci-source-*")
		if err != nil {
			return fmt.Errorf("create temporary source directory: %w", err)
		}
		defer utils.IgnoreError(func() error { return os.RemoveAll(temporary) })
		source = filepath.Join(temporary, "vulnerabilities.zip")
	}
	if err := requireDistinctArchives(source, output); err != nil {
		return err
	}
	sourceURL := os.Getenv("SOURCE_BUNDLE_URL")
	if scheme, _, _ := strings.Cut(sourceURL, ":"); strings.EqualFold(scheme, "file") {
		u, err := url.Parse(sourceURL)
		if err != nil {
			return fmt.Errorf("parse source file URL: %w", err)
		}
		if err := requireDistinctArchives(u.Path, output); err != nil {
			return err
		}
	}
	config, err := loadSelection()
	if err != nil {
		return err
	}
	expectedDigest := os.Getenv("SOURCE_BUNDLE_SHA256")
	input, info, err := openSource(ctx, source, sourceURL, expectedDigest)
	if err != nil {
		return err
	}
	defer utils.IgnoreError(input.Close)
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
		return fmt.Errorf("create output directory: %w", err)
	}
	staged, err := stageArchive(ctx, archive, outputDir, revision, config)
	if err != nil {
		return err
	}
	defer utils.IgnoreError(func() error { return os.Remove(staged) })
	digest, err := archiveChecksum(staged)
	if err != nil {
		return err
	}
	if checkReproducible {
		repeated, err := stageArchive(ctx, archive, outputDir, revision, config)
		if err != nil {
			return err
		}
		defer utils.IgnoreError(func() error { return os.Remove(repeated) })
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
		return "", fmt.Errorf("create staged output archive: %w", err)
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
		return "", fmt.Errorf("close staged output archive: %w", closeErr)
	}
	return name, nil
}

func requireDistinctArchives(source, output string) error {
	sourcePath, err := filepath.Abs(source)
	if err != nil {
		return fmt.Errorf("resolve source archive path: %w", err)
	}
	outputPath, err := filepath.Abs(output)
	if err != nil {
		return fmt.Errorf("resolve output archive path: %w", err)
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
		return errors.New("source and output ZIP paths must differ")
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
		return nil, nil, fmt.Errorf("stat source archive: %w", err)
	} else if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("source archive is not a regular file: %s", path)
	}

	input, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("open source archive: %w", err)
	}
	info, err = input.Stat()
	if err != nil {
		err = fmt.Errorf("stat open source archive: %w", err)
	} else if info.Size() == 0 {
		err = fmt.Errorf("source archive is empty: %s", path)
	} else {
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
		return fmt.Errorf("create source archive directory: %w", err)
	}
	staged, err := os.CreateTemp(dir, ".source-bundle.zip.*")
	if err != nil {
		return fmt.Errorf("create staged source archive: %w", err)
	}
	defer utils.IgnoreError(func() error { return os.Remove(staged.Name()) })
	defer utils.IgnoreError(staged.Close)

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("create source archive request: %w", err)
	}
	source, modified, err := openSourceURL(request)
	if err != nil {
		return err
	}
	defer utils.IgnoreError(source.Close)
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(staged, hash), source)
	if err != nil {
		return fmt.Errorf("read source archive: %w", err)
	}
	if written == 0 {
		return errors.New("downloaded source archive is empty")
	}
	if err := checkSourceDigest(fmt.Sprintf("%x", hash.Sum(nil)), expectedDigest); err != nil {
		return err
	}
	if err := staged.Close(); err != nil {
		return fmt.Errorf("close staged source archive: %w", err)
	}
	if !modified.IsZero() {
		if err := os.Chtimes(staged.Name(), modified, modified); err != nil {
			return fmt.Errorf("set staged source archive modification time: %w", err)
		}
	}
	if err := os.Rename(staged.Name(), path); err != nil {
		return fmt.Errorf("replace cached source archive: %w", err)
	}
	return nil
}

func openSourceURL(request *http.Request) (io.ReadCloser, time.Time, error) {
	if request.URL.Scheme == "file" {
		path, host := request.URL.Path, request.URL.Host
		if (host != "" && !strings.EqualFold(host, "localhost")) || !filepath.IsAbs(path) {
			return nil, time.Time{}, errors.New("source file URL must refer to an absolute local path")
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("stat source archive from file URL: %w", err)
		}
		if !info.Mode().IsRegular() {
			return nil, time.Time{}, fmt.Errorf("source archive is not a regular file: %s", path)
		}
		source, err := os.Open(path)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("open source archive from file URL: %w", err)
		}
		return source, info.ModTime(), nil
	}

	client := retryablehttp.NewClient()
	client.RetryMax = 3
	client.Logger = nil
	client.HTTPClient = &http.Client{Timeout: 15 * time.Minute}
	response, err := client.StandardClient().Do(request)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("download source archive: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		utils.IgnoreError(response.Body.Close)
		return nil, time.Time{}, fmt.Errorf("download source archive: HTTP %s", response.Status)
	}
	modified, _ := http.ParseTime(response.Header.Get("Last-Modified"))
	return response.Body, modified, nil
}

func archiveRevision(modified time.Time, previousValue string) (time.Time, error) {
	previous := int64(0)
	if previousValue != "" {
		parsed, err := strconv.ParseInt(previousValue, 10, 64)
		if err != nil || parsed < 0 || parsed > math.MaxUint32 {
			return time.Time{}, fmt.Errorf("invalid previous bundle member revision: %q", previousValue)
		}
		previous = parsed
	}
	revision := max(modified.Unix(), previous+2)
	// Go writes both a DOS date (starting in 1980) and unsigned 32-bit Unix seconds.
	// Round up to the next even second for DOS readers.
	if revision >= math.MaxUint32 || time.Unix(revision, 0).UTC().Year() < 1980 {
		return time.Time{}, fmt.Errorf("bundle member revision is out of range for ZIP: %d", revision)
	}
	return time.Unix(revision+revision%2, 0).UTC(), nil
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
		return "", fmt.Errorf("open archive for checksum: %w", err)
	}
	defer utils.IgnoreError(file.Close)
	return checksum(file)
}

func checksum(input io.Reader) (string, error) {
	hash := sha256.New()
	if _, err := io.Copy(hash, input); err != nil {
		return "", fmt.Errorf("read archive for checksum: %w", err)
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}
