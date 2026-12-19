# Entry point for the multi-cluster kind-ocp e2e framework. The sourced
# script remains the real interface (suites source it to compose stages);
# these targets are a convenience for local runs. See README.md.
#
#   MAIN_IMAGE_TAG=<tag> make up     # stage + deploy + verify
#   make clean                        # drop the local state/credentials dir
#   make test                         # the mocked bats unit tests

MC_CLUSTER_PREFIX ?= mc-ci
# Both guards exist for `clean`: an empty value would target the shared
# parent (/tmp/kind-mc-ci) and erase every prefix's state.
ifeq ($(strip $(MC_CLUSTER_PREFIX)),)
$(error MC_CLUSTER_PREFIX must be non-empty: it scopes clean's target)
endif
WORK ?= $(if $(TMPDIR),$(TMPDIR),/tmp)/kind-mc-ci/$(MC_CLUSTER_PREFIX)
ifeq ($(strip $(WORK)),)
$(error WORK must be non-empty: it scopes clean's target)
endif

.PHONY: up stage deploy verify clean test
up stage deploy verify:
	./setup-multicluster-ci.sh $@

clean:
	rm -rf "$(WORK)"

test:
	bats ../bats/kind_multicluster_framework.bats
