package services

import static java.nio.charset.StandardCharsets.UTF_8

import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.Paths

import com.google.protobuf.util.JsonFormat
import groovy.json.JsonSlurper
import groovy.transform.CompileStatic
import groovy.util.logging.Slf4j
import io.fabric8.kubernetes.api.model.Container
import io.fabric8.kubernetes.api.model.ContainerStateTerminated
import io.fabric8.kubernetes.api.model.ContainerStatus
import io.fabric8.kubernetes.api.model.EnvVar
import io.fabric8.kubernetes.api.model.Pod
import io.fabric8.kubernetes.api.model.PodSpec
import io.fabric8.kubernetes.api.model.Secret as K8sSecret
import io.fabric8.kubernetes.api.model.apps.DaemonSet
import io.fabric8.kubernetes.api.model.apps.Deployment as K8sDeployment
import org.yaml.snakeyaml.Yaml

import common.Constants
import io.stackrox.proto.api.v1.ClusterService.GetClustersRequest
import io.stackrox.proto.api.v1.ClustersServiceGrpc
import io.stackrox.proto.api.v1.Common
import io.stackrox.proto.storage.ClusterOuterClass
import io.stackrox.proto.storage.ClusterOuterClass.AdmissionControllerConfig
import io.stackrox.proto.storage.ClusterOuterClass.Cluster
import io.stackrox.proto.storage.ClusterOuterClass.ClusterMetadata.Type
import orchestratormanager.Kubernetes
import orchestratormanager.OrchestratorType
import util.Env
import util.Timer

@CompileStatic
@Slf4j
class ClusterService extends BaseService {
    static final DEFAULT_CLUSTER_NAME = "remote"

    private static final String SENSOR_NAMESPACE = Constants.STACKROX_NAMESPACE
    private static final String HELM_CLUSTER_CONFIG_SECRET = "helm-cluster-config"
    private static final String HELM_CLUSTER_CONFIG_KEY = "config.yaml"
    private static final String HELM_CONFIG_FP_ENV = "ROX_HELM_CLUSTER_CONFIG_FP"
    private static final String SENSOR_DEPLOYMENT = "sensor"
    private static final String ADMISSION_CONTROL_APP = "admission-control"
    private static final String COLLECTOR_APP = "collector"
    private static final String REPLACED_PODS_LOG_DIR = "replaced-pods"

    private static int updateClusterCount = 0
    // Set while an updateCluster call has not completed successfully, see updateCluster.
    private static boolean clusterUpdateIncomplete = false

    static ClustersServiceGrpc.ClustersServiceBlockingStub getClusterServiceClient() {
        return ClustersServiceGrpc.newBlockingStub(getChannel())
    }

    static List<Cluster> getClusters() {
        return getClusterServiceClient().getClusters(null).clustersList
    }

    static Cluster getCluster() {
        String clusterId = getClusterId()
        return getClusterServiceClient().getCluster(Common.ResourceByID.newBuilder().setId(clusterId).build()).cluster
    }

    static String getClusterId(String name = DEFAULT_CLUSTER_NAME) {
        return getClusterServiceClient().getClusters(
                GetClustersRequest.newBuilder().setQuery("Cluster:${name}").build()
        ).clustersList.find { it.name == name }?.id
    }

    static Boolean updateAdmissionController(AdmissionControllerConfig.Builder builder) {
        return updateAdmissionController(builder.build())
    }

    static Boolean updateAdmissionController(AdmissionControllerConfig config) {
        Cluster currentCluster = getCluster()
        if (currentCluster == null) {
            return false
        }

        Cluster cluster = currentCluster.toBuilder()
                .setDynamicConfig(
                        currentCluster.getDynamicConfig().toBuilder()
                                .setAdmissionControllerConfig(config)
                                .build()
                ).build()

        return updateCluster(cluster)
    }

    static Boolean updateAuditLogDynamicConfig(boolean disableAuditLogs) {
        Cluster currentCluster = getCluster()
        if (currentCluster == null) {
            return false
        }

        Cluster cluster = currentCluster.toBuilder()
                .setDynamicConfig(
                        currentCluster.getDynamicConfig().toBuilder()
                                .setDisableAuditLogs(disableAuditLogs)
                                .build()
                ).build()

        return updateCluster(cluster)
    }

    // updateCluster applies the dynamic config of the given cluster. All other fields are ignored.
    //
    // WORKAROUND: This replaces the usage of the removed PutCluster API (previously used to modify the dynamic
    // cluster config at runtime) without invasive changes to the test suite: callers keep using this method
    // unchanged.
    //
    // TODO(ROX-40083).
    //
    // There is no API for modifying cluster configuration. Instead, this rewrites the dynamic config in the
    // helm-cluster-config secret (rendered by the operator), which Sensor sends to Central on connect. Central only
    // applies it if the config fingerprint changed, hence a fresh fingerprint is set. Sensor refuses to start unless
    // that fingerprint matches its ROX_HELM_CLUSTER_CONFIG_FP env var, so the env var is updated as well, which
    // also rolls out a new Sensor pod.
    // This relies on operator reconciliation being paused for the SecuredCluster (as done in CI), otherwise the
    // operator may revert these changes.
    //
    // Since every applied change restarts Sensor (and its clients), this is a no-op if the dynamic config currently
    // in effect according to Central already equals the requested one. Central records the config as soon as the
    // new Sensor connects, i.e. before the remaining pods have been replaced, hence the no-op only applies if the
    // previous update completed successfully.
    //
    // Updating the dynamic config of a secured cluster now requires replacing pods (Sensor, admission control,
    // collector). CI only collects the logs of the pods existing at the end of the run, so the logs of the replaced
    // pods, including those of any container restarts, would be lost. Therefore their logs are saved to the QA debug
    // logs directory before they are replaced (see savePodLogs).
    static Boolean updateCluster(Cluster cluster) {
        try {
            if (!clusterUpdateIncomplete && getCluster()?.getDynamicConfig() == cluster.getDynamicConfig()) {
                log.info("Dynamic cluster config unchanged, skipping update")
                return true
            }
            clusterUpdateIncomplete = true

            String fingerprint = "qa-" + UUID.randomUUID()
            Kubernetes k8s = getOrchestrator()
            K8sSecret secret = k8s.getSecret(HELM_CLUSTER_CONFIG_SECRET, SENSOR_NAMESPACE)
            String configYaml = new String(Base64.getDecoder().decode(secret.data[HELM_CLUSTER_CONFIG_KEY]), UTF_8)

            Map<String, Object> config = new Yaml().load(configYaml) as Map<String, Object>
            Map<String, Object> clusterConfig = config["clusterConfig"] as Map<String, Object>
            clusterConfig["dynamicConfig"] = new JsonSlurper().parseText(
                    JsonFormat.printer().print(cluster.getDynamicConfig()))
            clusterConfig["configFingerprint"] = fingerprint

            String updatedYaml = new Yaml().dump(config)
            secret.data[HELM_CLUSTER_CONFIG_KEY] = Base64.getEncoder().encodeToString(updatedYaml.getBytes(UTF_8))
            k8s.updateSecret(secret)
            log.info("Updated dynamic cluster config in secret ${HELM_CLUSTER_CONFIG_SECRET}")

            Path podLogDir = getReplacedPodsLogDir(fingerprint)
            // Saved before the rollout starts, hence the last log lines of the old Sensor (e.g. its shutdown) are
            // not included.
            savePodLogs(k8s, SENSOR_DEPLOYMENT, podLogDir)
            setSensorConfigFingerprint(k8s, fingerprint)
            log.info("Set ${HELM_CONFIG_FP_ENV} on Sensor deployment, waiting for new Sensor to connect")

            Boolean success = waitForConfigFingerprint(fingerprint) &&
                    waitForSensorRollout(k8s) &&
                    restartSensorClients(k8s, podLogDir)
            clusterUpdateIncomplete = !success
            return success
        } catch (Exception e) {
            log.error("Error updating cluster", e)
            return false
        }
    }

    private static void setSensorConfigFingerprint(Kubernetes k8s, String fingerprint) {
        k8s.client.apps().deployments().inNamespace(SENSOR_NAMESPACE).withName(SENSOR_DEPLOYMENT)
                .edit { K8sDeployment d ->
                    PodSpec podSpec = d.spec.template.spec
                    List<Container> containers = podSpec.containers + (podSpec.initContainers ?: [])
                    int updated = 0
                    containers.each { Container c ->
                        c.env?.findAll { EnvVar e -> e.name == HELM_CONFIG_FP_ENV }?.each { EnvVar e ->
                            e.value = fingerprint
                            updated++
                        }
                    }
                    if (updated == 0) {
                        throw new IllegalStateException(
                                "No container in ${SENSOR_DEPLOYMENT} sets ${HELM_CONFIG_FP_ENV}")
                    }
                    return d
                }
    }

    // Waits until Central has received the config with the given fingerprint, i.e. a Sensor using it has connected.
    private static Boolean waitForConfigFingerprint(String fingerprint, int retries = 90, int intervalSeconds = 2) {
        Timer t = new Timer(retries, intervalSeconds)
        while (t.IsValid()) {
            try {
                if (getCluster()?.getHelmConfig()?.getConfigFingerprint() == fingerprint) {
                    log.info("Central applied cluster config with fingerprint ${fingerprint}")
                    return true
                }
            } catch (Exception e) {
                log.debug("Failed to get cluster while waiting for config fingerprint", e)
            }
        }
        log.error("Timed out waiting for Central to apply cluster config with fingerprint ${fingerprint}")
        return false
    }

    // Waits until the Sensor rollout has completed, i.e. only pods of the new revision are left and they are ready.
    private static Boolean waitForSensorRollout(Kubernetes k8s, int retries = 90, int intervalSeconds = 2) {
        Timer t = new Timer(retries, intervalSeconds)
        while (t.IsValid()) {
            K8sDeployment d = k8s.client.apps().deployments().inNamespace(SENSOR_NAMESPACE)
                    .withName(SENSOR_DEPLOYMENT).get()
            int desired = d?.spec?.replicas ?: 1
            List<Pod> pods = k8s.client.pods().inNamespace(SENSOR_NAMESPACE)
                    .withLabel("app", SENSOR_DEPLOYMENT).list().items
            if (d && (d.status?.observedGeneration ?: 0) >= (d.metadata.generation ?: 0) &&
                    d.status?.updatedReplicas == desired &&
                    pods.size() == desired && pods.every { Pod p -> isPodReady(k8s, p) }) {
                log.info("Sensor rollout completed")
                return true
            }
        }
        log.error("Timed out waiting for Sensor rollout to complete")
        return false
    }

    // Components connected to Sensor (admission control, collector and compliance) only notice the Sensor restart
    // once their streams to the old Sensor pod break, and then reconnect with a backoff. Until they have
    // reconnected, the events they send to Sensor (e.g. kube events, audit log events, process signals) are lost.
    // Restarting them makes them connect to the new Sensor right away.
    // Note: readiness does not strictly imply an established Sensor connection (admission control becomes ready
    // once it has settings, which may also come from its ConfigMap; collector has no readiness probe).
    private static Boolean restartSensorClients(Kubernetes k8s, Path podLogDir) {
        Map<String, Integer> desiredPods = [:]
        K8sDeployment admissionControl = k8s.client.apps().deployments().inNamespace(SENSOR_NAMESPACE)
                .withName(ADMISSION_CONTROL_APP).get()
        if (admissionControl) {
            desiredPods[ADMISSION_CONTROL_APP] = admissionControl.spec?.replicas ?: 0
        }
        DaemonSet collector = k8s.client.apps().daemonSets().inNamespace(SENSOR_NAMESPACE)
                .withName(COLLECTOR_APP).get()
        if (collector) {
            desiredPods[COLLECTOR_APP] = collector.status?.desiredNumberScheduled ?: 0
        }

        Map<String, Set<String>> oldPodUIDs = [:]
        desiredPods.keySet().each { String app ->
            oldPodUIDs[app] = getPodsOfApp(k8s, app).collect { Pod p -> p.metadata.uid } as Set<String>
            savePodLogs(k8s, app, podLogDir)
            k8s.client.pods().inNamespace(SENSOR_NAMESPACE).withLabel("app", app).delete()
            log.info("Deleted ${app} pods to make them reconnect to the new Sensor")
        }

        return desiredPods.every { String app, Integer desired ->
            waitForPodsReplaced(k8s, app, oldPodUIDs[app], desired)
        }
    }

    // Waits until the given number of ready pods of the given app exist and none of the old pods is left.
    private static Boolean waitForPodsReplaced(Kubernetes k8s, String app, Set<String> oldPodUIDs, int desired,
                                               int retries = 120, int intervalSeconds = 2) {
        Timer t = new Timer(retries, intervalSeconds)
        while (t.IsValid()) {
            List<Pod> pods = getPodsOfApp(k8s, app)
            if (pods.size() == desired && pods.every { Pod p ->
                !oldPodUIDs.contains(p.metadata.uid) && isPodReady(k8s, p)
            }) {
                log.info("All ${desired} ${app} pods restarted and ready")
                return true
            }
        }
        log.error("Timed out waiting for ${app} pods to be restarted and ready")
        return false
    }

    // Returns the directory for saving the logs of pods replaced by the given updateCluster invocation, or null if
    // debug collection is disabled (same condition as in Helpers.collectDebug()). Directories are numbered to
    // preserve the order of invocations.
    private static Path getReplacedPodsLogDir(String fingerprint) {
        updateClusterCount++
        if (!(Env.IN_CI || Env.GATHER_QA_TEST_DEBUG_LOGS) || Env.QA_TEST_DEBUG_LOGS == "") {
            return null
        }
        return Paths.get(Env.QA_TEST_DEBUG_LOGS, REPLACED_PODS_LOG_DIR,
                String.format("%03d-%s", updateClusterCount, fingerprint))
    }

    // Saves the logs of all containers of the pods of the given app, because CI only collects the logs of the pods
    // existing at the end of the run, so the logs of replaced pods would otherwise be lost. This includes the logs
    // of previous container instances, i.e. of container restarts, which CI would otherwise have flagged as
    // unexpected restarts. File naming follows scripts/ci/collect-service-logs.sh. Best effort: errors are only
    // logged.
    private static void savePodLogs(Kubernetes k8s, String app, Path dir) {
        if (dir == null) {
            return
        }
        try {
            Files.createDirectories(dir)
            getPodsOfApp(k8s, app).each { Pod pod ->
                List<ContainerStatus> statuses = (pod.status?.containerStatuses ?: []) +
                        (pod.status?.initContainerStatuses ?: [])
                statuses.each { ContainerStatus cs ->
                    savePodContainerLogs(k8s, pod.metadata.name, cs, dir)
                }
            }
            log.info("Saved logs of ${app} pods to ${dir}")
        } catch (Exception e) {
            log.warn("Failed to save logs of ${app} pods to ${dir}", e)
        }
    }

    private static void savePodContainerLogs(Kubernetes k8s, String podName, ContainerStatus cs, Path dir) {
        String prefix = "${podName}-${cs.name}"
        try {
            Files.writeString(dir.resolve("${prefix}.log"),
                    k8s.client.pods().inNamespace(SENSOR_NAMESPACE).withName(podName)
                            .inContainer(cs.name).getLog() ?: "")

            ContainerStateTerminated lastTerminated = cs.lastState?.terminated
            if (lastTerminated == null) {
                return
            }
            boolean success = lastTerminated.exitCode == 0
            Path previousLog = dir.resolve("${prefix}-${success ? "prev-success" : "previous"}.log")
            Files.writeString(previousLog,
                    k8s.client.pods().inNamespace(SENSOR_NAMESPACE).withName(podName)
                            .inContainer(cs.name).terminated().getLog() ?: "")
            if (!success) {
                log.warn("Container ${cs.name} of pod ${podName} restarted (exit code ${lastTerminated.exitCode}, " +
                        "reason ${lastTerminated.reason}) and is about to be replaced. " +
                        "Saved its previous log to ${previousLog}")
            }
        } catch (Exception e) {
            log.warn("Failed to save logs of container ${cs.name} of pod ${podName}", e)
        }
    }

    private static List<Pod> getPodsOfApp(Kubernetes k8s, String app) {
        return k8s.client.pods().inNamespace(SENSOR_NAMESPACE).withLabel("app", app).list().items
    }

    private static boolean isPodReady(Kubernetes k8s, Pod pod) {
        // podReady treats a pod without container statuses (i.e. not yet started) as ready.
        return pod.status?.containerStatuses && k8s.podReady(pod)
    }

    private static Kubernetes getOrchestrator() {
        return OrchestratorType.orchestrator ?: OrchestratorType.create(Env.mustGetOrchestratorType())
    }

    static deleteCluster(String clusterId) {
        try {
            getClusterServiceClient().deleteCluster(Common.ResourceByID.newBuilder().setId(clusterId).build())
        } catch (Exception e) {
            log.error("Error deleting cluster", e)
        }
    }

    static Boolean isEKS() {
        try {
            return ClusterService.getClusters().every {
                Cluster cluster ->
                    cluster.getStatus().getProviderMetadata().hasAws() &&
                            cluster.getStatus().getOrchestratorMetadata().getVersion().contains("eks")
            }
        } catch (Exception e) {
            log.error("Error getting cluster info", e)
        }
        return false
    }

    static Boolean isAzure() {
        try {
            return ClusterService.getClusters().every {
                Cluster cluster -> cluster.getStatus().getProviderMetadata().hasAzure()
            }
        } catch (Exception e) {
            log.error("Error getting cluster info", e)
        }
        return false
    }

    static Boolean isAKS() {
        try {
            return ClusterService.getClusters().every {
                Cluster cluster -> cluster.getStatus().getProviderMetadata().getCluster().getType() == Type.AKS
            }
        } catch (Exception e) {
            log.error("Error getting cluster info", e)
        }
        return false
    }

    static Boolean isOpenShift4() {
        return getCluster().getType() == ClusterOuterClass.ClusterType.OPENSHIFT4_CLUSTER
    }
}
