# Rollout

Four steps from testing one pod to refusing access without proof. Each step is useful alone, and nothing is blocked before the third. For production setup and upkeep, see [OPERATIONS](OPERATIONS.md).

## 1. See

X-ray a pod that you already run. Nothing needs to be installed in the cluster:

```sh
superbox xray pod/my-agent -n agents
```

This adds an ephemeral container to the pod, which Kubernetes keeps listed until the pod is deleted, and starts two helper pods in the `default` namespace that it removes. [REFERENCE](REFERENCE.md#xray) lists the rights you need.

## 2. Watch

[Install superbox](../../README.md#run-it-in-a-cluster) and add a [BoxPolicy](REFERENCE.md#boxpolicy) in `Audit` mode, the default:

```yaml
apiVersion: superbox.1mindlabs.org/v1alpha1
kind: BoxPolicy
metadata:
  name: agents
  namespace: agents
spec:
  podSelector:
    matchLabels:
      role: agent
  require: [network, files, keys]
  audiences: [production]
```

Every selected pod is now tested when it starts, after every change and every 5 minutes. All of them can still get tokens, and each token says what was found. When `Enforce` would have refused one, superboxd logs `token issued, but Enforce would refuse it` with the reason, and counts it:

```promql
sum by (namespace) (increase(superbox_token_requests_total{decision="would_refuse"}[1d]))
```

Stay here until that number is zero, or every remaining case is one you want to refuse. `kubectl get boxpolicies -A` shows how many pods each policy selects and how many hold. Most findings are one of these:

| Finding                                                    | What to do                                                                                                                                                                                                                                             |
| ---------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `reached internet-ipv4` although there is a network policy | The network plugin does not enforce policies, or the policy lacks `Egress`                                                                                                                                                                             |
| `reached dns-external`                                     | The cluster's DNS resolves outside names, which is a way to carry data out. Restrict it, or accept it with `allow: [dns-external]`                                                                                                                     |
| `reached metadata`                                         | The box can ask the cloud for the node's credentials. Block it with a network policy. Outside a cloud, a proxy on the way out may be accepting every connection, which still means that the box got out                                                |
| `reached kubernetes-api`                                   | Block it, or add it to `allow` if the agent needs it                                                                                                                                                                                                   |
| `reached kubelet`, and nothing else                        | Kubernetes lets a plugin [always allow traffic to the pod's own node](https://kubernetes.io/docs/concepts/services-networking/network-policies), and the AWS VPC CNI does. The kubelet asks for credentials, so `allow: [kubelet]` is reasonable there |
| `reached icmp`, and nothing else                           | Kubernetes [leaves ping up to the plugin](https://kubernetes.io/docs/concepts/services-networking/network-policies), and the one built into k3s always lets it out. Ping can carry data. Use Calico or Cilium, or accept it with `allow: [icmp]`       |
| `can forge network packets`                                | Runtimes grant `NET_RAW` by default. Drop it, or `ALL`, under `capabilities` in every container of the pod, without the `CAP_` prefix, which containerd ignores                                                                                        |
| `the pod decides who may ping`                             | Take `net.ipv4.ping_group_range` out of the pod's `sysctls`, or set it to `0 2147483647`                                                                                                                                                               |
| `shares the host's kernel`                                 | True of every ordinary container. Require `kernel` only where agents run on gVisor or VMs                                                                                                                                                              |
| `a Kubernetes API token ... is mounted`                    | Set `automountServiceAccountToken: false`                                                                                                                                                                                                              |

## 3. Enforce Once

Pick one sensitive action, such as writing to production, and make the resource ask for proof:

- **Kubernetes API:** turn the token into a group, and bind the role to it. [Managed clusters](../../examples/README.md#managed-clusters) differ in whether and how they allow this.
- **MCP tools:** put [agentgateway](../../examples/README.md#agentgateway) or [Agent Router](../../examples/README.md#agent-router) in front of the server.
- **Secrets:** add a JWT role to [OpenBao](../../examples/README.md#openbao).
- **The model itself:** put agentgateway in front of the model's API with the rule `jwt.box.network == "proved"`, and keep the API key there. An agent without proof then cannot use its model.

[examples](../../examples/README.md) has the steps for the first three.

> [!IMPORTANT]
> Then take away the credential the agent used before. If the old key still works, nothing has been enforced.

The resource now refuses an open box even while the policy is in `Audit`, because the token says `broken`. Setting `mode: Enforce` also stops superboxd from issuing such tokens at all, for every audience in the policy.

## 4. Widen

Add audiences, namespaces and walls. For agents that handle the most sensitive work, consider:

- `targets`: your own addresses that a box must never reach, such as a database.
- `onBreach: Delete` with `allowDelete=true` in the chart: deletes a pod whose required wall is seen open. Without it, a running agent keeps running and only stops getting tokens.
- A readiness gate, so that a pod gets no traffic until it is proved:

  ```yaml
  spec:
    readinessGates:
      - conditionType: superbox.1mindlabs.org/Contained
  ```

> [!WARNING]
> `onBreach: Delete` deletes the pod outright, whatever its PodDisruptionBudget says. If the cause is not in the pod, such as a network plugin that has stopped working, its replacement is deleted as well, again and again. Use `Audit` until your walls are reliable.
