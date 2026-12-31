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
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/stackrox/rox/pkg/utils"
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
		return errors.New("set CI_MINIMAL_OUTPUT_PATH to the destination ZIP path")
	}
	source := os.Getenv("SOURCE_BUNDLE_ZIP")
	if source == "" {
		return errors.New("set SOURCE_BUNDLE_ZIP to the source ZIP path")
	}
	if err := requireDistinctArchives(source, output); err != nil {
		return err
	}
	config, err := loadSelection()
	if err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open source ZIP: %w", err)
	}
	defer utils.IgnoreError(input.Close)
	info, err := input.Stat()
	if err != nil {
		return fmt.Errorf("stat source ZIP: %w", err)
	}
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
