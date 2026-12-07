package renderer

import (
	"bytes"
	"encoding/base64"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/image"
	"github.com/stackrox/rox/pkg/images/defaults"
	"github.com/stackrox/rox/pkg/utils"
	"github.com/stackrox/rox/pkg/zip"
)

// mode is the mode we want the renderer to function in.
//
//go:generate stringer -type=mode
type mode int

const (
	// centralTLSOnly renders only the central tls secret.
	centralTLSOnly mode = iota
	// centralDBTLSOnly renders only the central-db tls secret
	centralDBTLSOnly
	// scannerV4TLSOnly renders only the scanner v4 tls secrets.
	scannerV4TLSOnly
)

func postProcessConfig(c *Config, mode mode, imageFlavor defaults.ImageFlavor) error {
	// Ensure that default values are taken from the flavor if not provided explicitly in the parameteres
	if c.K8sConfig.MainImage == "" {
		c.K8sConfig.MainImage = imageFlavor.MainImage()
	}
	if c.K8sConfig.CentralDBImage == "" {
		c.K8sConfig.CentralDBImage = imageFlavor.CentralDBImage()
	}
	if c.K8sConfig.ScannerV4Image == "" {
		c.K8sConfig.ScannerV4Image = imageFlavor.ScannerV4Image()
	}
	if c.K8sConfig.ScannerV4DBImage == "" {
		c.K8sConfig.ScannerV4DBImage = imageFlavor.ScannerV4DBImage()
	}

	// Make all items in SecretsByteMap base64 encoded
	c.SecretsBase64Map = make(map[string]string)
	for k, v := range c.SecretsByteMap {
		c.SecretsBase64Map[k] = base64.StdEncoding.EncodeToString(v)
	}

	if c.HelmImage == nil {
		c.HelmImage = image.GetDefaultImage()
	}

	return nil
}

func renderAndExtractSingleFileContents(c Config, mode mode, imageFlavor defaults.ImageFlavor) ([]byte, error) {
	return renderAndExtractFileContents(c, mode, imageFlavor, 1)
}

func renderAndExtractFileContents(c Config, mode mode, imageFlavor defaults.ImageFlavor, numFiles int) ([]byte, error) {
	files, err := render(c, mode, imageFlavor)
	if err != nil {
		return nil, err
	}

	if len(files) != numFiles {
		return nil, utils.ShouldErr(errors.Errorf("expected %d but got %d files when rendering in mode %s", numFiles, len(files), mode))
	}

	if len(files) == 1 {
		// Short circuit if a single file.
		return files[0].Content, nil
	}

	var buf bytes.Buffer
	for i, f := range files {
		if i > 0 {
			buf.WriteString("\n\n---\n\n")
		}
		_, err = buf.Write(f.Content)
		if err != nil {
			return nil, err
		}
	}

	return buf.Bytes(), nil
}

// RenderCentralTLSSecretOnly renders just the file that contains the central-tls secret.
func RenderCentralTLSSecretOnly(c Config, imageFlavor defaults.ImageFlavor) ([]byte, error) {
	return renderAndExtractSingleFileContents(c, centralTLSOnly, imageFlavor)
}

// RenderCentralDBTLSSecretOnly renders just the file that contains the central-db-tls secret
func RenderCentralDBTLSSecretOnly(c Config, imageFlavor defaults.ImageFlavor) ([]byte, error) {
	return renderAndExtractSingleFileContents(c, centralDBTLSOnly, imageFlavor)
}

// RenderScannerV4TLSSecretOnly renders just the file that contains the scanner-v4-tls secret.
func RenderScannerV4TLSSecretOnly(c Config, imageFlavor defaults.ImageFlavor) ([]byte, error) {
	// Separate secrets for indexer, matcher, and db expected
	return renderAndExtractFileContents(c, scannerV4TLSOnly, imageFlavor, 3)
}

func render(c Config, mode mode, imageFlavor defaults.ImageFlavor) ([]*zip.File, error) {
	err := postProcessConfig(&c, mode, imageFlavor)
	if err != nil {
		return nil, err
	}

	return renderNew(c, mode, imageFlavor)
}
