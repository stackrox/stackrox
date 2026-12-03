# Native Go FIPS in ACS images

The main, operator, Scanner V4, and roxctl Konflux builds use
`GOFIPS140=certified` to select the Go cryptographic module. Each builder
sets `fips140=auto` in its build-stage copy of go.mod. Red Hat Go reads
the Linux node's FIPS flag at process startup. Compiling the default into
the executable also covers direct Kubernetes commands and roxctl copied
out of the image. [Go module selection](https://go.dev/doc/security/fips140#go-fips-140-module) · [Red Hat Go 1.26 implementation](https://github.com/golang-fips/go/blob/go1.26-fips-release/patches/004-host-fips-auto.patch)

The OpenShift Red Hat OpenTelemetry Collector selects the same mode via
an image environment variable. OpenShift Lightspeed chose an always-on
default for portability across toolchains. ACS keeps the shared module
on upstream Go defaults because upstream Go 1.26 panics during crypto
initialization with `fips140=auto`. FIPS-specific CI explicitly sets
`fips140=on` so its coverage is independent of the runner's node mode.
[Collector Dockerfile](https://github.com/openshift/redhat-opentelemetry-collector/blob/9016c46647db247ab80868dcb0167856afbbf514/Dockerfile.art#L50) · [Lightspeed decision](https://github.com/openshift/ols/blob/e7ff95633eb1ec86fe3b4c6a1ea7971b3be18907/.ai/spec/decisions/0050-native-go-fips.md)

The TLS compliance E2E configures a non-FIPS cluster to allow only
X25519MLKEM768. Forcing native FIPS on activated the operator's group
filter, removed the sole requested group, and left Go serving its default
groups. Switching the test to P-256 lost hybrid-only client and server
coverage. A test-only environment override would leave deployed images
with the same mismatch. [Original test](https://github.com/stackrox/stackrox/pull/23820) · [Failed scan](https://github.com/stackrox/stackrox/actions/runs/47133954812/job/144389708121) · [OpenShift filter](https://github.com/openshift/library-go/blob/dbcad7febe41/pkg/crypto/tls_fips.go#L9-L60)
