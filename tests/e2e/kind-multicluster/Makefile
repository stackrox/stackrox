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
