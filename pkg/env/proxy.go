package env

var (
	// CentralProxyCertPath is the path to the TLS certificate for the proxy server.
	CentralProxyCertPath = RegisterSetting("ROX_CENTRAL_PROXY_CERT_PATH",
		WithDefault("/run/secrets/stackrox.io/proxy-tls/tls.crt"))

	// CentralProxyKeyPath is the path to the TLS private key for the proxy server.
	CentralProxyKeyPath = RegisterSetting("ROX_CENTRAL_PROXY_KEY_PATH",
		WithDefault("/run/secrets/stackrox.io/proxy-tls/tls.key"))

	// CentralProxyPort is the port on which the proxy server listens.
	CentralProxyPort = RegisterSetting("ROX_CENTRAL_PROXY_PORT", WithDefault(":9444"))

	// CentralProxyEnabled enables configured Central proxy clients on Kubernetes and OpenShift.
	// The chart and the operator resolve the sensor.centralProxy.enabled default, true on
	// OpenShift and false otherwise, and always set the env var explicitly, so the binary
	// default only applies to a Sensor image newer than its deployment render.
	CentralProxyEnabled = RegisterBooleanSetting("ROX_CENTRAL_PROXY_ENABLED", false)
)
