package zipdownload

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/roxctl"
	"github.com/stackrox/rox/pkg/utils"
	"github.com/stackrox/rox/roxctl/common/download"
	"github.com/stackrox/rox/roxctl/common/environment"
	"github.com/stackrox/rox/roxctl/common/logger"
)

// GetZipOptions specifies a request to download a zip file
type GetZipOptions struct {
	Path, Method, BundleType string
	Body                     []byte
	Timeout                  time.Duration
	OutputDir                string
	OutputFileName           string
}

func storeZipFile(respBody io.Reader, fileName, outputDir, bundleType string, log logger.Logger) error {
	outputFile := fileName
	if outputDir != "" {
		if err := os.MkdirAll(outputDir, 0755); err != nil {
			return errors.Wrapf(err, "could not create output directory %q", outputDir)
		}
		outputFile = filepath.Join(outputDir, outputFile)
	}

	file, err := os.Create(outputFile)
	if err != nil {
		return errors.Wrapf(err, "Could not create file %q", outputFile)
	}
	if _, err := io.Copy(file, respBody); err != nil {
		_ = file.Close()
		return errors.Wrap(err, "error writing to ZIP file")
	}
	if err := file.Close(); err != nil {
		return errors.Wrap(err, "error writing to ZIP file")
	}
	log.InfofLn("Successfully wrote %s zip file to %q", bundleType, filepath.Join(outputDir, fileName))

	return nil
}

// GetZip downloads a zip from the given endpoint.
// bundleType is used for logging.
func GetZip(opts GetZipOptions, env environment.Environment) error {
	client, err := env.HTTPClient(opts.Timeout)
	if err != nil {
		return errors.Wrap(err, "creating HTTP client")
	}
	resp, err := client.DoReqAndVerifyStatusCode(opts.Path, opts.Method, http.StatusOK, bytes.NewBuffer(opts.Body))
	if err != nil {
		return errors.Wrap(err, "could not download zip")
	}
	defer utils.IgnoreError(resp.Body.Close)

	zipFileName := opts.OutputFileName
	if opts.OutputFileName == "" {
		zipFileName, err = download.ParseFilenameFromHeader(resp.Header)
		if err != nil {
			zipFileName = fmt.Sprintf("%s.zip", opts.BundleType)
			env.Logger().WarnfLn("could not obtain output file name from HTTP response: %v.", err)
			env.Logger().InfofLn("Defaulting to filename %q", zipFileName)
		}
	}

	// If containerized, then write a zip file to stdout
	if roxctl.InMainImage() {
		if _, err := io.Copy(environment.CLIEnvironment().InputOutput().Out(), resp.Body); err != nil {
			return errors.Wrap(err, "Error writing out zip file")
		}
		env.Logger().InfofLn("Successfully wrote %s zip file", opts.BundleType)
		return nil
	}

	return storeZipFile(resp.Body, zipFileName, opts.OutputDir, opts.BundleType, env.Logger())
}
