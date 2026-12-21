include $(CURDIR)/../make/env.mk

ROX_PROJECT=tests
TESTFLAGS=-race -p 1 -timeout 30m

TOPLEVEL=$(CURDIR)/..

.PHONY: all
all: test
	@echo "+ $@"
	@$(MAKE) report JUNIT_OUT=all-tests-results

.PHONY: compatibility-tests
compatibility-tests:
	@echo "+ $@"
	@GOTAGS=$(GOTAGS),test,test_compatibility $(TOPLEVEL)/scripts/go-test.sh -cover $(TESTFLAGS) -v $(shell go list -e ./... | grep -v generated | grep -v vendor) 2>&1 | tee test.log
	@$(MAKE) report JUNIT_OUT=compatibility-tests-results

.PHONY: destructive-tests
destructive-tests:
	@echo "+ $@"
	@GOTAGS=$(GOTAGS),test,destructive ../scripts/go-test.sh -cover -v -run TestClusterDeletion 2>&1 | tee test.log
	@$(MAKE) report JUNIT_OUT=destructive-tests-results

.PHONY: external-backup-tests
external-backup-tests:
	@echo "+ $@"
	@GOTAGS=$(GOTAGS),test,externalbackups ../scripts/go-test.sh -cover -v -run TestExternalBackup 2>&1 | tee test.log
	@$(MAKE) report JUNIT_OUT=external-backup-tests-results

# The freshness tests add minutes of time-based waits, so the suite needs a longer timeout.
.PHONY: compliance-v2-tests
compliance-v2-tests:
	@GOTAGS=$(GOTAGS),test,compliance ../scripts/go-test.sh -timeout 45m -cover -v -run TestComplianceV2 2>&1 | tee test.log
	@$(MAKE) report JUNIT_OUT=compliance-v2-tests-results

# The compliance_multicluster tag keeps this test out of the legacy
# compliance-v2-tests target above: the tag system cannot express "not these
# tags", and the legacy target runs on Prow with a single cluster, where this
# test's >=2-cluster precondition can never hold.
.PHONY: compliance-v2-multicluster-tests
compliance-v2-multicluster-tests:
	@bash -o pipefail -c 'GOTAGS=$(GOTAGS),test,compliance,compliance_multicluster ../scripts/go-test.sh -count=1 -timeout 45m -cover -v -run "^TestComplianceV2MultiClusterScanFanout$$" . 2>&1 | tee test.log'; rc=$$?; \
	grep -q '^--- PASS: TestComplianceV2MultiClusterScanFanout' test.log || { echo "test.log has no '--- PASS: TestComplianceV2MultiClusterScanFanout' line: the run selected zero tests (build tag or test name drift?)" >&2; rc=1; }; \
	$(MAKE) report JUNIT_OUT=compliance-v2-multicluster-tests-results || exit 1; \
	exit $$rc

.PHONY: vm-scanning-tests
vm-scanning-tests:
	@echo "+ $@"
	@bash -o pipefail -c 'GOTAGS=$(GOTAGS),test,test_e2e_vm $(TOPLEVEL)/scripts/go-test.sh -cover $(TESTFLAGS) -v . 2>&1 | tee test.log'; rc=$$?; \
	$(MAKE) report JUNIT_OUT=vm-scanning-tests-results; \
	exit $$rc

include ../make/stackrox.mk
