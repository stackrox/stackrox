package services

import static java.nio.charset.StandardCharsets.UTF_8

import com.google.protobuf.util.JsonFormat
import groovy.json.JsonSlurper
import groovy.transform.CompileStatic
import groovy.util.logging.Slf4j
import io.fabric8.kubernetes.api.model.Container
import io.fabric8.kubernetes.api.model.EnvVar
import io.fabric8.kubernetes.api.model.PodSpec
import io.fabric8.kubernetes.api.model.Secret as K8sSecret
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
    // There is no API for modifying cluster configuration. Instead, this rewrites the dynamic config in the
    // helm-cluster-config secret (rendered by the operator), which Sensor sends to Central on connect. Central only
    // applies it if the config fingerprint changed, hence a fresh fingerprint is set. Sensor refuses to start unless
    // that fingerprint matches its ROX_HELM_CLUSTER_CONFIG_FP env var, so the env var is updated as well, which
    // also rolls out a new Sensor pod.
    // This relies on operator reconciliation being paused for the SecuredCluster (as done in CI), otherwise the
    // operator may revert these changes.
    static Boolean updateCluster(Cluster cluster) {
        try {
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

            setSensorConfigFingerprint(k8s, fingerprint)
            log.info("Set ${HELM_CONFIG_FP_ENV} on Sensor deployment, waiting for new Sensor to connect")

            return waitForConfigFingerprint(fingerprint)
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
