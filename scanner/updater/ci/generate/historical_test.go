package main

// These exact fixture expectations require older feed data.
func isHistoricalFinding(image, scope, pkg, version, id string) bool {
	// Current RHEL advisories cover the nodejs binary at epoch 0. They do
	// not cover this epoch-1 binary or its source package.
	if image == "quay.io/rhacs-eng/qa:sandbox-nodejs-10" && scope == "rhel:8" &&
		pkg == "nodejs-full-i18n" && version == "1:10.21.0-3.module+el8.2.0+7071+d2377ea3" {
		return id == "RHSA-2021:0548" || id == "RHSA-2021:0735"
	}
	if image != "quay.io/rhacs-eng/qa:apache-server-scannerci" || scope != "ubuntu:14.04" ||
		pkg != "cron" || version != "3.0pl1-124ubuntu2" {
		return false
	}
	switch id {
	case "CVE-2017-9525", "CVE-2019-9704", "CVE-2019-9705", "CVE-2019-9706":
		return true
	}
	return false
}
