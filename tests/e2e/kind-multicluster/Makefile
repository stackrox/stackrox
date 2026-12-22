.PHONY: up stage deploy verify clean test
up stage deploy verify clean:
	./setup-multicluster-ci.sh $@

test:
	bats ../bats/kind_multicluster_framework.bats
