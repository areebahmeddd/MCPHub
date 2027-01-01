# Testing

What is tested where, and how to run it.

| Command     | Needs                                                     | Time            |
| ----------- | --------------------------------------------------------- | --------------- |
| `make test` | Go. The probe's own tests only run on Linux               | Under 1 minute  |
| `make lint` | Go, Helm                                                  | About 1 minute  |
| `make e2e`  | Docker with 4 CPUs and 6 GB, kind, kubectl, Helm, openssl | About 6 minutes |

CI runs all three on every pull request, with the unit tests on macOS and Windows too, `govulncheck`, and a check that generated files are current. `make e2e` runs once per network plugin. The kindnet run is on arm64 and adds IPv6. A release starts with the same jobs.

## End-to-End Tests

[scripts/e2e.sh](../../scripts/e2e.sh) creates a kind cluster with three nodes, installs superbox from the chart, makes the API server accept its tokens with [examples/kubernetes-api.yaml](../../examples/kubernetes-api.yaml), runs [test/e2e](../../test/e2e) and deletes the cluster. It uses its own kubeconfig and leaves yours alone.

| Variable    | Default   | Meaning                                         |
| ----------- | --------- | ----------------------------------------------- |
| `CNI`       | `kindnet` | Network plugin: `kindnet`, `calico` or `cilium` |
| `IP_FAMILY` | `ipv4`    | `dual` adds IPv6, with kindnet                  |
| `RUN`       |           | Run only the tests that match this expression   |
| `KEEP`      |           | Set to `1` to keep the cluster                  |

```sh
CNI=cilium RUN=TestExample KEEP=1 make e2e
```

They cover:

| Area                | Tested                                                                                                                                                                                       |
| ------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Tokens              | A proved box reaches production. An open one is refused in `Enforce` and told apart in `Audit`. Wrong audience, unbound token, garbage, and a token that superbox issued itself are rejected |
| Proof ends          | Network policy removed and put back, pod replaced, container added, second policy                                                                                                            |
| Forgery             | An admin may not write a report. With superboxd's own rights: report edited, signature edited, another box's evidence copied in                                                              |
| Network checks      | A name server that the box hides, extra targets and the allow list                                                                                                                           |
| Breach              | The pod is deleted                                                                                                                                                                           |
| Failure of superbox | The leader is killed, the signing keys are deleted                                                                                                                                           |
| Command line        | X-ray of a pod and of open, closed and untrustworthy containers, `explain`, and `verify` with genuine and altered evidence                                                                   |
| README              | Both agents of the example fetch a token from inside                                                                                                                                         |

## By Hand

These are too heavy or too particular for every pull request. Repeat them before a release that touches what they cover. The times are rough, and include creating the cluster and downloading images.

| What                             | How                                                                                                                                                                                                                                                                       | Time                           |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------ |
| gVisor and Kata Containers       | A pod with the RuntimeClass must report `kernel` as `proved` and `kernel_type` as `gvisor` or `vm`. Kata needs `/dev/kvm`. In kind, use its Cloud Hypervisor runtime and give the node a `/dev/shm` of a few GB. GKE Sandbox and AKS Pod Sandboxing offer both ready-made | gVisor 15 minutes, Kata 1 hour |
| The gateways, OpenBao, OpenShell | Follow [examples](../../examples/README.md) with a proved and an open box                                                                                                                                                                                                 | 30 minutes                     |
| cert-manager                     | Install without `tls.existingSecret`, then follow the README                                                                                                                                                                                                              | 10 minutes                     |
| Amazon EKS                       | Follow the README with [the issuer behind an API gateway](../guide/OPERATIONS.md#behind-a-proxy-or-load-balancer). Kill all of superboxd while many boxes ask for tokens: no open box may get one                                                                         | 1 hour                         |
| Google GKE, Azure AKS            | Turn on [network policies](../guide/OPERATIONS.md#network-plugins) and follow the README. On AKS, make the API server accept the tokens. On GKE, use the agentgateway example                                                                                             | 1 hour each                    |
| OpenShift                        | Run [MicroShift](https://github.com/microshift-io/microshift) in Podman, then follow the README and [OpenShift](../guide/OPERATIONS.md#openshift). Also test a box from a Deployment, which gets the constraint `restricted-v2`                                           | 30 minutes                     |
| k3s and minikube                 | Follow the README. On k3s, also reach `/keys` through Traefik                                                                                                                                                                                                             | 15 minutes each                |
| Podman, Swarm                    | X-ray an open and a closed container                                                                                                                                                                                                                                      | 5 minutes                      |
| Load                             | 100 boxes on one node with an interval of 1 minute. All must be proved within 3 minutes of being created, on a machine with 4 CPUs                                                                                                                                        | 10 minutes                     |

## Writing Tests

- A bug fix comes with a test that fails without it.
- Test judgment in `internal/box` with plain values. Use the fake clients for what is published, and a real cluster for anything that depends on a network plugin, the kubelet or the API server's checks.
- A test that expects "blocked" must also show that the same thing gets through when the wall is open.
