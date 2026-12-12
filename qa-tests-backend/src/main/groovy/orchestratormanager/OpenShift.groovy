package orchestratormanager

import static util.Helpers.withRetry

import groovy.transform.CompileStatic
import io.stackrox.annotations.Retry
import groovy.util.logging.Slf4j
import io.fabric8.kubernetes.api.model.ContainerBuilder
import io.fabric8.kubernetes.api.model.Pod
import io.fabric8.kubernetes.api.model.PodBuilder
import io.fabric8.kubernetes.client.KubernetesClientException
import io.fabric8.openshift.api.model.ProjectRequest
import io.fabric8.openshift.api.model.ProjectRequestBuilder
import io.fabric8.openshift.api.model.Route
import io.fabric8.openshift.api.model.RouteBuilder
import io.fabric8.openshift.api.model.SecurityContextConstraints
import io.fabric8.openshift.client.OpenShiftClient
import util.Env
import util.Timer

@Slf4j
@CompileStatic
class OpenShift extends Kubernetes {
    // Probe pod used to wait until a just-(re)created SCC becomes visible to
    // the admission plugin. Must be small and prefetched; see awaitSccAdmission.
    private static final String SCC_PROBE_IMAGE = 'quay.io/rhacs-eng/qa-multi-arch-busybox:1.30'
    private static final String SCC_PROBE_NAME_PREFIX = 'scc-admission-probe-'

    OpenShiftClient oClient

    OpenShift(String ns) {
        super(ns)
        oClient = client.adapt(OpenShiftClient)
    }

    OpenShift() {
        this('default')
    }

    @Override
    @Retry()
    void ensureNamespaceExists(String ns) {
        ProjectRequest projectRequest = new ProjectRequestBuilder()
                .withNewMetadata()
                .withName(ns)
                .addToLabels("project", ns)
                .endMetadata()
                .build()

        provisionNamespaceUnlessTerminating(ns) {
            oClient.projectrequests().create(projectRequest)
        }

        provisionDefaultServiceAccount(ns)

        boolean sccUpdated = false
        try {
            String sccName = "anyuid"
            if (Env.CI_JOB_NAME =~ /^(rosa|aro)-/ || Env.CI_JOB_NAME =~ /^osd-/) {
                log.debug "Using a non default SCC"
                sccName = "qatest-anyuid"
            }
            SecurityContextConstraints anyuid = oClient.securityContextConstraints().withName(sccName).get()
            if (anyuid != null &&
                    (!anyuid.users.contains("system:serviceaccount:" + ns + ":default") ||
                            !anyuid.allowHostNetwork ||
                            !anyuid.allowHostDirVolumePlugin ||
                            !anyuid.allowHostPorts
                    )) {
                log.debug "Adding system:serviceaccount:${ns}:default to ${sccName} user list"
                anyuid.with {
                    // (Note: + string concatenation here to avoid json unmarshal errors
                    users.addAll(["system:serviceaccount:" + ns + ":default"])
                    setAllowHostNetwork(true)
                    setAllowHostDirVolumePlugin(true)
                    setAllowHostPorts(true)
                    setAllowPrivilegedContainer(true)
                    setRequiredDropCapabilities([])
                    setAllowedCapabilities(["*"])
                    setAllowedUnsafeSysctls(["*"])
                }
                oClient.securityContextConstraints().createOrReplace(anyuid)
                sccUpdated = true
            }
        } catch (Exception e) {
            log.warn("could not check if namespace exists", e)
        }
        if (sccUpdated) {
            // The admission plugin reads SCCs through a cached informer, so the
            // just-extended SCC may not be visible to pod admission yet. Wait
            // for it to become visible before any deployment is created, or pods
            // get admitted under the restricted SCC and crash-loop (ROX-28857).
            awaitSccAdmission(ns)
        }
    }

    /*
        Wait until a just-(re)created SCC is visible to the pod admission plugin.

        Admission reads SecurityContextConstraints through a cached informer that
        lags storage, so immediately after createOrReplace a privileged pod may
        still be rejected as if the SCC were unaugmented. The probe pod requires
        privileges that only the augmented SCC grants, so creating it is a direct
        probe of the admission path rather than of the stored object. Retried
        briefly; throws if the SCC never becomes visible to admission.
     */
    private void awaitSccAdmission(String ns) {
        // Unique name: a lingering probe pod from a previous attempt must not
        // make this probe fail with 409.
        String probeName = SCC_PROBE_NAME_PREFIX + java.util.UUID.randomUUID().toString().substring(0, 8)
        Pod probe = new PodBuilder()
                .withNewMetadata().withName(probeName).withNamespace(ns).endMetadata()
                .withNewSpec()
                    .withRestartPolicy('Never')
                    .withContainers(new ContainerBuilder()
                            .withName('probe')
                            .withImage(SCC_PROBE_IMAGE)
                            .withCommand(['true'])
                            .withNewSecurityContext().withPrivileged(true).endSecurityContext()
                            .build())
                .endSpec()
                .build()

        Timer timer = new Timer(45, 2) // ~90s budget
        while (timer.IsValid()) {
            try {
                oClient.pods().inNamespace(ns).create(probe)
                try {
                    oClient.pods().inNamespace(ns).withName(probeName).delete()
                } catch (Exception e) {
                    log.warn("could not delete SCC admission probe pod in namespace ${ns}", e)
                }
                log.info("SCC is visible to admission in namespace ${ns} after ${timer.SecondsSince()}s")
                return
            } catch (KubernetesClientException e) {
                if (e.code != 403) {
                    throw e
                }
                log.debug("SCC update not visible to admission yet in namespace ${ns}; retrying")
            }
        }
        throw new OrchestratorManagerException("Timed out waiting for the updated SCC to become visible to pod admission in namespace ${ns}")
    }

    /*
        Deployment Methods
    */

    @Override
    List<String> getDeploymentCount(String ns) {
        return oClient.apps().deployments().inNamespace(ns).list().getItems().collect { it.metadata.name } +
                oClient.deploymentConfigs().inNamespace(ns).list().getItems().collect { it.metadata.name }
    }

    /*
        Route Methods
    */

    @Override
    @SuppressWarnings('BuilderMethodWithSideEffects')
    void createRoute(String routeName, String namespace) {
        log.debug "Creating a route: " + routeName
        withRetry(2, 3) {
            Route route = new RouteBuilder().withNewMetadata().withName(routeName).endMetadata()
                    .withNewSpec().withNewTo().withName(routeName).endTo().endSpec().build()
            oClient.routes().inNamespace(namespace).createOrReplace(route)
        }
    }

    @Override
    void deleteRoute(String routeName, String namespace) {
        log.debug "Deleting a route: " + routeName
        withRetry(2, 3) {
            Route route = new RouteBuilder().withNewMetadata().withName(routeName).endMetadata().build()
            oClient.routes().inNamespace(namespace).delete(route)
        }
    }

    // Routes are OpenShift-specific, so the base class cannot delete them.
    // Delete them after the parent's workload cleanup and before the namespace
    // itself is deleted.
    @Override
    void deleteManagedWorkloads(String ns) {
        super.deleteManagedWorkloads(ns)
        try {
            oClient.routes().inNamespace(ns).delete()
        } catch (KubernetesClientException e) {
            if (e.code != 404) {
                log.warn "Route delete during namespace cleanup failed: ${e.message}"
            }
        }
    }

    @Override
    String waitForRouteHost(String serviceName, String namespace) {
        log.debug "Waiting for route: " + serviceName
        int retries = (int) (maxWaitTimeSeconds / sleepDurationSeconds)
        Timer t = new Timer(retries, sleepDurationSeconds)
        while (t.IsValid()) {
            Route route = oClient.routes().inNamespace(namespace).withName(serviceName).get()
            if (route?.status?.ingress?.size() > 0) {
                log.debug "Route Host: " + route.status.ingress[0].host
                return route.status.ingress[0].host
            }
        }
        log.warn("Could not get route host in ${t.SecondsSince()} seconds")
        return null
    }
}
