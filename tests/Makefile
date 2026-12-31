include $(CURDIR)/../make/env.mk

ROX_PROJECT=tests
TESTFLAGS=-race -p 1 -timeout 45m

TOPLEVEL=$(CURDIR)/..

race_flag = $(lastword $(filter -race -race=%,$(patsubst --race%,-race%,$(1))))
go_race := $(call race_flag,$(or $(GOFLAGS),$(shell go env GOFLAGS)))
test_race := $(lastword $(go_race) $(call race_flag,$(TESTFLAGS)))
race_enabled := -race -race=1 -race=t -race=T -race=true -race=TRUE -race=True

ifneq ($(filter $(race_enabled),$(test_race)),)
test-common compatibility-tests vm-scanning-tests: private export CGO_ENABLED := $(RACE_TEST_CGO)
endif
ifneq ($(filter $(race_enabled),$(go_race)),)
test-integration destructive-tests external-backup-tests compliance-v2-tests: private export CGO_ENABLED := $(RACE_TEST_CGO)
endif

test_packages = $(shell CGO_ENABLED=$(CGO_ENABLED) go list -e $(test_race) ./... | grep -v generated | grep -v vendor)
test-integration: private test_race := $(go_race)

.PHONY: all
all: test
	@echo "+ $@"
	@$(MAKE) report JUNIT_OUT=all-tests-results

.PHONY: compatibility-tests
compatibility-tests:
	@echo "+ $@"
	@GOTAGS=$(GOTAGS),test,test_compatibility $(TOPLEVEL)/scripts/go-test.sh -cover $(TESTFLAGS) -v $(test_packages) 2>&1 | tee test.log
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

# Prow provides only one cluster for compliance-v2-tests.
.PHONY: compliance-v2-multicluster-tests
compliance-v2-multicluster-tests:
	@bash -o pipefail -c 'GOTAGS=$(GOTAGS),test,compliance,compliance_multicluster ../scripts/go-test.sh -count=1 -timeout 45m -cover -v -run "^(TestLoadMultiClusterTargets|TestComplianceV2MultiClusterScanFanout)$$" . 2>&1 | tee test.log'; rc=$$?; \
	if [ $$rc -eq 0 ] && ! grep -q '^--- PASS: TestComplianceV2MultiClusterScanFanout' test.log; then echo 'Go exited successfully without passing the fan-out test' >&2; rc=1; fi; \
	$(MAKE) report JUNIT_OUT=compliance-v2-multicluster-tests-results || exit 1; \
	exit $$rc

.PHONY: vm-scanning-tests
vm-scanning-tests:
	@echo "+ $@"
	@bash -o pipefail -c 'GOTAGS=$(GOTAGS),test,test_e2e_vm $(TOPLEVEL)/scripts/go-test.sh -cover $(TESTFLAGS) -v . 2>&1 | tee test.log'; rc=$$?; \
	$(MAKE) report JUNIT_OUT=vm-scanning-tests-results; \
	exit $$rc

include ../make/stackrox.mk
