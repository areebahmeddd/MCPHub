#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1 # Git Bash would rewrite paths meant for containers

cni=${CNI:-kindnet}
calico_version=v3.33.1
cilium_version=1.20.6

cluster=superbox-e2e-$cni
address=10.96.200.10 # the API server cannot resolve cluster names
tag=e2e-$(date +%s)
work=bin/$cluster
export KUBECONFIG=$work/kubeconfig

rm -rf "$work"
mkdir -p "$work/authentication"

cleanup() {
  status=$?
  if ((status)); then
    kubectl get pods -A || true
    kubectl logs -n superbox-system deployment/superboxd --all-pods --prefix --tail=50 || true
  fi
  if [[ -z ${KEEP:-} ]]; then
    kind delete cluster --name "$cluster"
    docker image rm "superboxd:$tag" "superbox-probe:$tag" >/dev/null || true
  else
    echo "The cluster is still running. Use it with KUBECONFIG=$KUBECONFIG and remove it with: kind delete cluster --name $cluster"
  fi
  exit $status
}

# The API server reads its authentication config when it starts, so the
# certificate has to exist before the cluster does.
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve -nodes -days 2 \
  -keyout "$work/tls.key" -out "$work/tls.crt" -subj "/CN=superboxd" \
  -addext "subjectAltName=IP:$address,DNS:superboxd.superbox-system.svc" 2>"$work/openssl.log"
{
  echo '      certificateAuthority: |'
  sed 's/^/        /' "$work/tls.crt"
} >"$work/ca.yaml"
sed -e "s|https://superbox.example.com|https://$address|" -e "/audiences:/r $work/ca.yaml" \
  examples/kubernetes-api.yaml >"$work/authentication/config.yaml"

trap cleanup EXIT
kind create cluster --name "$cluster" --config - <<YAML
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
networking:
  ipFamily: ${IP_FAMILY:-ipv4}
  disableDefaultCNI: $([[ $cni == kindnet ]] && echo false || echo true)
nodes:
  - role: control-plane
    extraMounts:
      - hostPath: $work/authentication
        containerPath: /etc/superbox
        readOnly: true
  - role: worker
  - role: worker
kubeadmConfigPatches:
  - |
    kind: ClusterConfiguration
    apiServer:
      extraArgs:
        - name: authentication-config
          value: /etc/superbox/config.yaml
      extraVolumes:
        - name: superbox
          hostPath: /etc/superbox
          mountPath: /etc/superbox
          readOnly: true
YAML

preload() {
  local archive=$work/images.tar platform
  platform=linux/$(docker version --format '{{.Server.Arch}}')
  for image in "$@"; do docker pull --quiet --platform "$platform" "$image"; done
  docker save --platform "$platform" --output "$archive" "$@"
  kind load image-archive --name "$cluster" "$archive"
  rm "$archive"
}
images_in() { grep -oE 'image: *"?[^"@ ]+' | sed -E 's/image: *"?//' | sort -u; }

case $cni in
  calico)
    curl -fsSL --retry 5 -o "$work/calico.yaml" "https://raw.githubusercontent.com/projectcalico/calico/$calico_version/manifests/calico.yaml"
    preload $(images_in <"$work/calico.yaml")
    kubectl apply --server-side -f "$work/calico.yaml" >/dev/null
    ;;
  cilium)
    # Loaded images have no registry digest.
    helm template cilium oci://quay.io/cilium/charts/cilium --version $cilium_version -n kube-system \
      --set operator.replicas=1,image.useDigest=false,operator.image.useDigest=false,envoy.image.useDigest=false >"$work/cilium.yaml"
    preload $(images_in <"$work/cilium.yaml")
    kubectl apply --server-side -f "$work/cilium.yaml" >/dev/null
    ;;
esac
kubectl wait --for=condition=Ready nodes --all --timeout=6m
kubectl rollout status -n kube-system deployment/coredns --timeout=10m

for target in superboxd superbox-probe; do
  docker build --quiet --target "${target#superbox-}" --tag "$target:$tag" .
done
kind load docker-image --name "$cluster" "superboxd:$tag" "superbox-probe:$tag"

kubectl create namespace agents
kubectl create namespace boxes
kubectl create namespace superbox-system
kubectl create secret tls superboxd-tls -n superbox-system --cert "$work/tls.crt" --key "$work/tls.key"
kubectl apply -f examples/kubernetes-rbac.yaml
helm install superbox charts/superbox -n superbox-system --wait --timeout 3m \
  --set 'namespaces={agents,boxes}' --set allowDelete=true --set probe.settle=3s \
  --set image.superboxd=superboxd,image.probe=superbox-probe,image.tag="$tag" \
  --set issuer="https://$address",service.clusterIP="$address",tls.existingSecret=superboxd-tls

kubectl create configmap superbox-ca -n agents --from-file=ca.crt="$work/tls.crt"
kubectl apply -f examples/agents.yaml

go build -o "$work/" ./cmd/superbox
SUPERBOX=../../$work/superbox PROBE_IMAGE=superbox-probe:$tag KUBECONFIG=../../$KUBECONFIG go test -tags e2e -count 1 -timeout 20m -v ${RUN:+-run "$RUN"} ./test/e2e
