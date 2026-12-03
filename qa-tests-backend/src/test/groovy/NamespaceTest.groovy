import static util.Helpers.withRetry

import io.stackrox.proto.api.v1.SearchServiceOuterClass

import services.ClusterService
import services.NamespaceService

import org.junit.Assume
import spock.lang.IgnoreIf
import spock.lang.Tag

@Tag("PZ")
class NamespaceTest extends BaseSpecification {

    @Tag("BAT")
    @IgnoreIf({ System.getenv("OPENSHIFT_CI_CLUSTER_CLAIM") in ["openshift-4", "openshift-ipi"] })
    def "Verify namespace details"() {
        // https://issues.redhat.com/browse/ROX-6844
        Assume.assumeFalse(ClusterService.isOpenShift4())

        given:
        "ACS and Orchestrator have the same namespaces"
        // A namespace deleted by an earlier suite can still be listed while the
        // namespace controller empties it, and Central only drops it after
        // sensor reports the deletion. Wait for the orchestrator's list to stop
        // changing so a diff reflects a real mismatch and not cleanup in flight.
        List<String> terminating = orchestrator.waitForNamespaceListToSettle()
        if (!terminating.isEmpty()) {
            log.warn "Namespaces still terminating before the comparison: ${terminating}"
        }
        List<String> orchestratorNamespaces = new ArrayList<>()
        Map<String, String> stackroxNamespaces
        withRetry(3, 5) {
            stackroxNamespaces = new HashMap<>()
            orchestratorNamespaces = orchestrator.getNamespaces()

            NamespaceService.getNamespaces().collect {
                stackroxNamespaces.put(it.metadata.name, it.metadata.id)
            }
            if (stackroxNamespaces.keySet().size() != orchestratorNamespaces.size()) {
                log.info "There is a difference in the namespace count"
                log.info "Stackrox has ${stackroxNamespaces.keySet().size()}, " +
                        "the orchestrator has ${orchestratorNamespaces.size()}"
                log.info "In this diff, 'removed' means 'missing in orchestrator but given in ACS', " +
                        "whereas 'added' - the other way round"
                log.info JAVERS.compare(stackroxNamespaces.keySet().sort(), orchestratorNamespaces.sort())
                        .prettyPrint()
            }
            assert stackroxNamespaces.keySet().sort() == orchestratorNamespaces.sort()
            assert !orchestratorNamespaces.isEmpty()
        }
        expect:
        "Namespace details should match the resources in the orchestrator"
        for (String ns : orchestratorNamespaces) {
            withRetry(5, 5) {
                // Retrieve the namespace details from ACS and the orchestrator
                def orchestratorNamespaceDetails = orchestrator.getNamespaceDetailsByName(ns)
                def stackroxNamespaceDetails = NamespaceService.getNamespace(stackroxNamespaces.get(ns))

                log.info "Comparing namespace ${ns}"
                if (stackroxNamespaceDetails.numDeployments != orchestratorNamespaceDetails.deployments.size()) {
                    log.info "There is a difference in the deployment count for namespace ${ns}"
                    log.info "Stackrox has ${stackroxNamespaceDetails.numDeployments}, " +
                            "the orchestrator has ${orchestratorNamespaceDetails.deployments.size()}"
                    log.info "This diff may help with debug, however deployment names may be different between APIs"
                    log.info "In this diff, 'removed' means 'missing in orchestrator but given in ACS', " +
                            "whereas 'added' - the other way round"
                    List<String> stackroxDeploymentNames = Services.getDeployments(
                            SearchServiceOuterClass.RawQuery.newBuilder().setQuery(
                                    "Namespace:${ stackroxNamespaceDetails.metadata.name }").build()
                    )*.name
                    log.info JAVERS.compare(stackroxDeploymentNames, orchestratorNamespaceDetails.deployments)
                            .prettyPrint()
                }
                verifyAll(stackroxNamespaceDetails) {
                    numDeployments == orchestratorNamespaceDetails.deployments.size()
                    metadata.clusterId == ClusterService.getClusterId()
                    metadata.name == orchestratorNamespaceDetails.name
                    metadata.labelsMap == orchestratorNamespaceDetails.labels
                    numSecrets == orchestratorNamespaceDetails.secretsCount
                    numNetworkPolicies == orchestratorNamespaceDetails.networkPolicyCount
                }
            }
        }
    }
}
