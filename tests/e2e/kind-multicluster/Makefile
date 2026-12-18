# Entry point for the multi-cluster kind-ocp e2e framework. The sourced
# script remains the real interface (suites source it to compose stages);
# these targets are a convenience for local runs. See README.md.
#
#   MAIN_IMAGE_TAG=<tag> make up     # stage + deploy + verify
#   make clean                        # drop the local state/credentials dir
#   make test                         # the mocked bats unit tests

MC_CLUSTER_PREFIX ?= mc-ci
WORK ?= $(if $(TMPDIR),$(TMPDIR),/tmp)/kind-mc-ci/$(MC_CLUSTER_PREFIX)

.PHONY: up stage deploy verify clean test
up stage deploy verify:
	./setup-multicluster-ci.sh $@

clean:
	rm -rf "$(WORK)"

test:
	bats ../../bats/kind_multicluster_framework.bats
