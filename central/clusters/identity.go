package clusters

import (
	"time"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/centralsensor"
	"github.com/stackrox/rox/pkg/mtls"
	"github.com/stackrox/rox/pkg/uuid"
)

// CertBundle contains a bundle of generated certificates for each service type
type CertBundle map[storage.ServiceType]*mtls.IssuedCert

// IssueSecuredClusterInitCertificates creates a cert bundle which holds init certificates which have a UUID nil cluster id
// These certificates are used to register new clusters at central.
// All certificates share the same init bundle UUID written in the OU subject field.
func IssueSecuredClusterInitCertificates() (CertBundle, uuid.UUID, error) {
	initID := centralsensor.RegisteredInitCertClusterID
	certs := make(CertBundle)
	bundleID := uuid.NewV4()
	for _, serviceType := range centralsensor.AllSecuredClusterServices {
		issuedCert, err := mtls.IssueNewCert(mtls.NewInitSubject(initID, serviceType, bundleID))

		if err != nil {
			return certs, bundleID, err
		}
		certs[serviceType] = issuedCert
	}
	return certs, bundleID, nil
}

// IssueSecuredClusterCRSCertificates creates a cert which holds init certificates which have a UUID nil cluster id
// These certificates are used to register new clusters at central.
// All certificates share the same init bundle UUID written in the OU subject field.
func IssueSecuredClusterCRSCertificates(validUntil time.Time) (*mtls.IssuedCert, uuid.UUID, error) {
	crsID := uuid.NewV4()
	cert, err := mtls.IssueNewCrsCert(crsID, validUntil)
	if err != nil {
		return nil, uuid.Nil, err
	}
	return cert, crsID, nil
}
