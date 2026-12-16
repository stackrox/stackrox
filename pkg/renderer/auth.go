package renderer

import (
	"bytes"

	"github.com/stackrox/rox/pkg/auth/htpasswd"
	"github.com/stackrox/rox/pkg/grpc/client/authn/basic"
	"github.com/stackrox/rox/pkg/random"
)

const (
	adminUsername = basic.DefaultUsername

	autogenPasswordLength = 25
)

// CreateHtpasswd creates the contents for the htpasswd secret.
func CreateHtpasswd(password string) ([]byte, error) {
	hf := htpasswd.New()
	if err := hf.Set(adminUsername, password); err != nil {
		return nil, err
	}
	buf := new(bytes.Buffer)
	err := hf.Write(buf)
	return buf.Bytes(), err
}

// CreatePassword generates an alphanumeric password
func CreatePassword() string {
	return random.GenerateString(autogenPasswordLength, random.AlphanumericCharacters)
}
