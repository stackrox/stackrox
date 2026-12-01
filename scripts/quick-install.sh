#!/usr/bin/env bash
set -euo pipefail

SMALL_INSTALL=false
REPO_BASE="https://raw.githubusercontent.com/stackrox/stackrox/refs/heads/master"

case "${1:-}" in
    -h|--help)
        echo -e "Usage:\n\tquick-install.sh [options]"
        echo " "
        echo "Installs StackRox via the community operator."
        echo " "
        echo "options:"
        echo "-h, --help                show brief help"
        echo "-s, --small               reduce StackRox resource requirements for small clusters"
        exit 0
        ;;
    -s|--small)
        SMALL_INSTALL=true
        ;;
esac

if [[ "$SMALL_INSTALL" == "true" ]]; then
    CENTRAL_CR="${REPO_BASE}/operator/install/platform_v1alpha1_central_small.yaml"
    SECURED_CLUSTER_CR="${REPO_BASE}/operator/install/platform_v1alpha1_securedcluster_small.yaml"
else
    CENTRAL_CR="${REPO_BASE}/operator/install/platform_v1alpha1_central.yaml"
    SECURED_CLUSTER_CR="${REPO_BASE}/operator/install/platform_v1alpha1_securedcluster.yaml"
fi

echo "Adding the stackrox/helm-charts/opensource repository to Helm."
helm repo add stackrox https://raw.githubusercontent.com/stackrox/helm-charts/main/opensource/
helm repo update stackrox

echo "Installing the StackRox operator."
helm install --wait --namespace stackrox-operator-system --create-namespace \
    stackrox-operator stackrox/stackrox-operator

echo "Creating the stackrox namespace and applying the Central custom resource."
kubectl create namespace stackrox
kubectl apply -f "${CENTRAL_CR}"

echo "Waiting for Central to be ready."
until kubectl -n stackrox get deployment central &>/dev/null; do sleep 5; done
kubectl -n stackrox rollout status deployment central --timeout=5m

echo "Setting up Central port-forward."
kubectl -n stackrox port-forward deploy/central --pod-running-timeout=1m0s 8000:8443 > /dev/null 2>&1 &

echo "Generating and applying a Cluster Registration Secret."
kubectl -n stackrox get secrets central-htpasswd --template='{{.data.password | base64decode}}' | \
kubectl -n stackrox exec -i deploy/central -- bash -c \
  'ROX_ADMIN_PASSWORD=$(cat) roxctl --insecure-skip-tls-verify central crs generate crs1 -o -' | \
kubectl -n stackrox apply -f -

echo "Applying the SecuredCluster custom resource."
kubectl apply -f "${SECURED_CLUSTER_CR}"

ROX_ADMIN_PASSWORD="$(kubectl -n stackrox get secrets central-htpasswd \
    --template='{{.data.password | base64decode}}')"

echo -e "
\033[1;32mStackRox is now installed!\033[0m

Dashboard:  https://localhost:8000/main/dashboard
Username:   admin
Password:   ${ROX_ADMIN_PASSWORD}

Please store the password securely."
