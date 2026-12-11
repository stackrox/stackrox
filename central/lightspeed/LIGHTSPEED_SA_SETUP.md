# Lightspeed Service Account Security Setup

## Overview

The Lightspeed client now supports using a dedicated service account token with minimal privileges instead of Central's elevated privileges. This prevents Lightspeed from inheriting Central's Kubernetes RBAC permissions.

## Setup Instructions

### 1. Create Dedicated Service Account in OpenShift

Create a new service account in the same namespace as Central (e.g., `stackrox-central` or `stackrox`):

```bash
kubectl create serviceaccount lightspeed-ai -n stackrox
```

### 2. Create Role with Minimal Permissions (Optional)

If Lightspeed queries need to access Kubernetes API (unlikely for LLM queries):

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: lightspeed-ai-minimal
  namespace: stackrox
rules: []  # No permissions - Lightspeed doesn't need K8s API access
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: lightspeed-ai-minimal
  namespace: stackrox
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: lightspeed-ai-minimal
subjects:
- kind: ServiceAccount
  name: lightspeed-ai
  namespace: stackrox
```

### 3. Extract the Service Account Token

```bash
kubectl get secret -n stackrox $(kubectl get secret -n stackrox | grep lightspeed-ai-token | awk '{print $1}') -o jsonpath='{.data.token}' | base64 -d
```

Save this token securely - it will be mounted into Central's pod.

### 4. Mount Token in Central Pod

In the Central Helm values or deployment spec, mount the Lightspeed SA token:

```yaml
# Example for Helm values
central:
  extraVolumes:
    - name: lightspeed-token
      secret:
        secretName: lightspeed-ai-token
        
  extraVolumeMounts:
    - name: lightspeed-token
      mountPath: /var/run/secrets/lightspeed
      readOnly: true

  env:
    - name: ROX_LIGHTSPEED_TOKEN_PATH
      value: "/var/run/secrets/lightspeed/token"
```

Or in a standard K8s deployment:

```yaml
spec:
  containers:
  - name: central
    env:
    - name: ROX_LIGHTSPEED_TOKEN_PATH
      value: "/var/run/secrets/lightspeed/token"
    volumeMounts:
    - name: lightspeed-token
      mountPath: /var/run/secrets/lightspeed
      readOnly: true
  volumes:
  - name: lightspeed-token
    secret:
      secretName: lightspeed-ai-token
```

## Configuration

### Environment Variables

- **`ROX_LIGHTSPEED_TOKEN_PATH`**: Path to the dedicated Lightspeed service account token file
  - If set: Uses the token from this path (least-privilege mode)
  - If not set: Falls back to Central's default service account token (backward compatible)

- **`ROX_LIGHTSPEED_ENDPOINT`**: URL of the OpenShift Lightspeed API
  - Default: `https://lightspeed-app-server.openshift-lightspeed.svc:8443`

## Security Benefits

✅ **Least Privilege**: Lightspeed uses only necessary permissions
✅ **Token Isolation**: OLS cannot access Central's elevated RBAC through token forwarding
✅ **Secret Protection**: Lightspeed SA has no access to `gcp-cloud-credentials` or other secrets
✅ **Backward Compatible**: Works without config if no dedicated SA is set up

## Verification

After deployment, check Central logs:

```bash
kubectl logs -n stackrox deployment/central | grep -i lightspeed
```

Look for:
- `reading Lightspeed token from /var/run/secrets/lightspeed/token` - Indicates custom token is being used
- `Lightspeed query` - Shows queries are being processed
