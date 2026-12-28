# Operations

How to set up superbox for production, keep it running and troubleshoot it. The settings named here belong to the chart and are described in [values.yaml](../../charts/superbox/values.yaml).

## Before Production

### Network Plugins

superbox needs a plugin that enforces network policies. `superbox xray` on a pod with a deny-all policy shows whether yours does. Choose one that also isolates a pod before its containers start:

| Plugin         | A pod's first second                                                                                                                                                                                         |
| -------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Calico, Cilium | Closed                                                                                                                                                                                                       |
| kindnet        | Closed, with kube-network-policies [1.2.0](https://github.com/kubernetes-sigs/kube-network-policies/releases/tag/v1.2.0) or later                                                                            |
| AWS VPC CNI    | Open for about 2 seconds, unless `NETWORK_POLICY_ENFORCING_MODE` is `strict`. In strict mode every pod in the cluster needs a policy that allows its traffic. The chart brings those for superbox's own pods |

Managed clusters differ in what you have to turn on:

| Service           | Network policies                                                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Alibaba Cloud ACK | [Terway with NetworkPolicy enabled](https://alibabacloud.com/help/en/ack/ack-managed-and-ack-dedicated/user-guide/use-network-policies). Flannel ignores them   |
| Amazon EKS        | [`enableNetworkPolicy` on the VPC CNI add-on](https://docs.aws.amazon.com/eks/latest/userguide/cni-network-policy-configure.html). Not enforced on Fargate      |
| Azure AKS         | [A network policy engine](https://learn.microsoft.com/en-us/azure/aks/use-network-policies), preferably Cilium                                                  |
| DigitalOcean      | [Always on](https://docs.digitalocean.com/products/kubernetes/details/features), with Cilium                                                                    |
| Google GKE        | [Always on in Autopilot](https://docs.cloud.google.com/kubernetes-engine/docs/concepts/autopilot-overview). In Standard, enable Dataplane V2                    |
| OVHcloud          | [Always on](https://docs.ovhcloud.com/en/guides/public-cloud/containers-orchestration/managed-kubernetes/understanding-mks-architecture), with Calico or Cilium |
| Red Hat OpenShift | [Always on](https://docs.okd.io/latest/networking/network_security/network_policy/about-network-policy.html), with OVN-Kubernetes                               |
| Scaleway Kapsule  | On with Cilium, [the default](https://github.com/scaleway/scaleway-cli/blob/master/docs/commands/k8s.md), or Calico                                             |

### OpenShift

OpenShift lets a pod run only under the user IDs of its namespace, and the probe has one of its own. Allow superboxd to use the built-in [security context constraint](https://docs.okd.io/latest/authentication/managing-security-context-constraints.html) `nonroot-v2` in each namespace that holds boxes:

```sh
kubectl create rolebinding superboxd-scc -n agents \
  --clusterrole=system:openshift:scc:nonroot-v2 --serviceaccount=superbox-system:superboxd
```

Boxes keep the constraint they have. Without this right they stay untested, and their events say `unable to validate against any security context constraint`.

### Service Meshes

Keep boxes out of a mesh that adds a sidecar, such as Istio. The sidecar accepts every connection itself and brings a token and network rights of its own, so the network and keys walls are [not proved](../spec/THREAT-MODEL.md#what-a-round-does-not-see), however closed the box is.

### The Issuer URL

[Resources](../../examples/README.md) must be able to reach `issuer` over TLS and trust its certificate. The API server usually cannot resolve cluster names, so give superboxd a name outside the cluster, or use the address of its Service [as in the example](../../examples/README.md#kubernetes-api). Changing the issuer later means changing every resource.

### Behind a Proxy or Load Balancer

superboxd speaks TLS itself. In front of it, use one of these:

| Setup                                                       | What to do                                                                                        |
| ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| Load balancer (layer 4), or a proxy that passes TLS through | Put the issuer's name on superboxd's certificate with `tls.certManager.dnsNames`                  |
| Proxy or Ingress that ends TLS and starts it again          | Give the proxy the CA from the Secret `superboxd-tls`, and connect to port 443 over HTTPS         |
| Proxy that ends TLS and speaks plain HTTP to the cluster    | Set `service.http=true` and connect to port 80. Tokens then cross the cluster network unencrypted |
| API gateway or CDN                                          | Like the two above, depending on how it reaches the cluster. Set `issuer` to its public address   |

If only resources use this route, allow nothing but `/keys` and `/.well-known/openid-configuration`. Boxes can ask for tokens at the Service. superboxd does not look at the caller's address, so no headers have to be forwarded. If `issuer` has a path, the proxy must remove it before it passes a request on.

The public keys may be cached for 5 minutes, and superboxd says so in `Cache-Control`. A CDN must not be set to keep them for longer than 30 minutes, or resources will refuse good tokens after the keys change. Tokens are never cached.

### Certificates

Without `tls.certManager.issuerRef` or `tls.existingSecret`, the chart makes a private CA that lasts 10 years, and cert-manager renews the certificate under it. Give resources the CA, `ca.crt` in the Secret `superboxd-tls`, and not the certificate itself.

### Outside Checks

By default boxes and superboxd try to reach Cloudflare's 1.1.1.1. Before production, set `outside` to a machine that you control, so that tests do not depend on somebody else's service. superboxd must be able to reach it and boxes must not. If superboxd cannot, the check is inconclusive and nothing can be proved. In a closed network with a private CA, also set `outside.host` to an empty string, so that an accepted connection is enough.

### Images

A tag in a registry can be moved to another image, and a digest cannot. To pin both images, [verify them](../../SECURITY.md#verifying-a-release) and set `image.superboxd` and `image.probe` to names with a digest, such as `ghcr.io/areebahmeddd/superboxd@sha256:...`.

## Day to Day

### Capacity

A round takes about as long as `probe.timeout`, since a blocked connection has to time out, plus 0.5 seconds. So `probe.concurrency` must be at least _boxes × (timeout + 0.5 s) ÷ interval_: 600 boxes with the default timeout and an interval of 5 minutes need 7, and the default is 30. After lost keys all boxes are tested at once, and 600 of them then take a little over a minute. Token requests are cheap, but each one with a service account token costs the API server a TokenReview.

### Metrics

superboxd serves Prometheus metrics on port 8080:

| Metric                            | What it tells you                                                                         |
| --------------------------------- | ----------------------------------------------------------------------------------------- |
| `superbox_boxes`                  | How many boxes are proved, unproved or broken, by namespace and wall                      |
| `superbox_token_requests_total`   | How many tokens were issued or refused, and how many `Enforce` would refuse, by namespace |
| `superbox_rounds_total`           | How many rounds completed, failed or are waiting for the probe to start                   |
| `superbox_round_duration_seconds` | How long a round takes, to check the [capacity](#capacity)                                |

The pods carry the usual `prometheus.io/scrape` annotations. For the Prometheus Operator, point a PodMonitor at the port `metrics`. Every replica reports the same number of boxes, so take the maximum. Three alerts are worth having. Let the last two wait until they have lasted for 15 minutes:

```promql
# A box can get out.
max by (namespace) (superbox_boxes{wall="network", status="broken"}) > 0
# Proof has run out or cannot be given.
max by (namespace) (superbox_boxes{wall="network", status="unproved"}) > 0
# superboxd is down, or no replica of it tests.
absent(leader_election_master_status{name="superboxd"} == 1)
```

### Audit Records

Each BoxReport holds signed evidence that [`superbox verify`](REFERENCE.md#verify) can check anywhere. Only the latest report on a pod is kept, and it is deleted with the pod, so copy the evidence you want to keep. Store `keys.pem` with it: replaced keys are published for 48 hours only.

### Outages

Proof lasts for twice the policy's `interval`. If testing stops working, boxes keep the proof they had until then, and lose it afterwards. A longer interval tolerates longer outages and notices a silent change later. Changes to the pod, its network policies or its box policy always end the proof within moments. The pod's `Contained` condition is only as current as superboxd: if all replicas are down, it stays as it was, and so does a readiness gate.

### Keys

Signing keys live in the Secret `superboxd-keys` and are replaced every 30 days, each published for 1 hour before it is used.

> [!WARNING]
> Anyone who can read that Secret can forge proof. Give no person or tool access to it that does not need it.

To replace the keys after a leak, delete the Secret and restart superboxd:

```sh
kubectl delete secret superboxd-keys -n superbox-system
kubectl rollout restart deployment/superboxd -n superbox-system
```

Boxes are tested again, and resources accept the new tokens once they reload `/keys`. Until they do, they may also accept the old ones, so restart those that matter most.

## Changes

### Namespaces

To stop testing a namespace, take it out of `namespaces` and run `helm upgrade` _before_ you delete it. Otherwise the upgrade fails, and a superboxd that restarts never becomes ready, because it waits for every namespace on its list. Running copies carry on. Install superbox once per cluster.

### Upgrades

`helm upgrade` does not update CRDs. Do that first:

```sh
helm show crds oci://ghcr.io/areebahmeddd/charts/superbox --version X.Y.Z | kubectl apply --server-side --force-conflicts -f -
```

Each running pod gets the new probe next to the old one.

### Uninstalling

> [!WARNING]
> If your pods have the [readiness gate](ROLLOUT.md#4-widen), take it out first, or new ones will never be ready.

`helm uninstall` leaves the CRDs, the signing keys and the certificate. Remove them when you no longer need the records, which deletes all policies and reports:

```sh
helm uninstall superbox -n superbox-system
kubectl delete crd boxpolicies.superbox.1mindlabs.org boxreports.superbox.1mindlabs.org
kubectl delete namespace superbox-system
```

Probes and the `Contained` condition stay in running pods until those are recreated. The probes wait and do nothing.

## Troubleshooting

`superbox explain pod/NAME` says why a token would be refused. superboxd's log has the reason for every refusal. The box itself is not told, because the reason would help an attacker.

| Symptom                                       | Cause                                                                                              |
| --------------------------------------------- | -------------------------------------------------------------------------------------------------- |
| `the caller is not a box that superbox tests` | No policy selects the pod, or its namespace is not in `namespaces`                                 |
| `more than one BoxPolicy selects this pod`    | A pod may only be under one, so that it is clear what was required of it                           |
| `the probe is starting: ErrImagePull`         | The node cannot pull the probe image. Set `image.probe` to one it can                              |
| `an admission webhook changes the probe`      | Exempt the probe, or set `image.probe` to the name that the webhook turns it into                  |
| `gave up after 5 probes were stopped`         | Something keeps killing the probe, such as the agent's memory limit. Fix that and recreate the pod |
| `the probe was starved of CPU time`           | The agent uses up the pod's CPU limit                                                              |
| `its ports are used up`                       | The agent holds every port it can get, which could hide a way out. Recreate the pod                |
| `internet-ipv4 was inconclusive`              | superboxd cannot get out either. See [Outside Checks](#outside-checks)                             |
| `superboxd may not delete pods`               | A policy says `onBreach: Delete`, and the chart was installed without `allowDelete=true`           |
