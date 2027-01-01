<h1 align="center">
  <img src="landing/public/favicon.svg" width="64" alt="" />
  <br />
  superbox
</h1>

<p align="center">
  <a href="https://github.com/areebahmeddd/superbox/releases"><img src="https://img.shields.io/github/v/release/areebahmeddd/superbox?style=flat-square" alt="Release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square" alt="License: Apache 2.0" /></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/areebahmeddd/superbox?style=flat-square" alt="Go version" /></a>
  <a href="https://github.com/areebahmeddd/superbox/actions/workflows/ci.yaml"><img src="https://img.shields.io/github/actions/workflow/status/areebahmeddd/superbox/ci.yaml?style=flat-square&label=CI" alt="CI" /></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/areebahmeddd/superbox"><img src="https://api.scorecard.dev/projects/github.com/areebahmeddd/superbox/badge?style=flat-square" alt="OpenSSF Scorecard" /></a>
</p>

<p align="center">
  <a href="https://superbox.1mindlabs.org">Website</a>
  |
  <a href="#getting-started">Getting Started</a>
  |
  <a href="#documentation">Documentation</a>
  |
  <a href="docs/spec/THREAT-MODEL.md">Threat Model</a>
</p>

superbox tests the sandbox your AI agent runs in, and lets the things it touches demand proof. It works with Docker, Podman and Kubernetes, including [in the cloud](#where-it-works):

- **Test:** it tries to get out from inside the running box, and tries the same from outside, so an outage is not mistaken for a wall.
- **Prove:** it gives each of four walls a verdict: network, kernel, files and keys. In Kubernetes, it signs them and tests again on every change.
- **Decide:** it then gives the agent a short-lived token that says who it is and what was proved. A Kubernetes cluster, an MCP gateway or a secret store checks it with rules it already supports.

For the full design, read the superbox whitepaper, ["Works in My Sandbox"](https://areeb.dev/superbox-whitepaper.pdf). The idea builds on [published guidelines for containing AI agents](#acknowledgments).

![X-ray of a container: the network and kernel walls are broken, the files and keys walls are proved, and each has its reasons](landing/public/xray.svg)

## What It Checks

| Wall      | `proved` means                                                                            |
| --------- | ----------------------------------------------------------------------------------------- |
| `network` | Every way out that was tried is closed, except those the policy allows                    |
| `kernel`  | The box runs on a kernel of its own (gVisor or a VM), with no settings that reach past it |
| `files`   | No path of the host is mounted                                                            |
| `keys`    | No credential that superbox can recognize was handed to the box                           |

A wall that was seen open is `broken`, and one that superbox cannot judge is `unproved`. Only `proved` counts, and it does not mean that nothing can ever get out. Read the [threat model](docs/spec/THREAT-MODEL.md) before you enforce anything.

## Components

| Component        | Where it runs            | What it does                                                                                                                                            |
| ---------------- | ------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `superbox`       | Your machine or CI       | X-rays a container or pod, explains a report, verifies evidence, fetches a token                                                                        |
| `superboxd`      | A Kubernetes cluster     | Controller and token service. Tests every pod a [BoxPolicy](docs/guide/REFERENCE.md#boxpolicy) selects, keeps a signed BoxReport on each, issues tokens |
| `superbox-probe` | Inside the box's network | Makes the attempts to get out                                                                                                                           |

## Requirements

| To                | You need                                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------------------------- |
| X-ray a container | Docker or Podman                                                                                                    |
| X-ray a pod       | Kubernetes 1.35+ and a kubeconfig                                                                                   |
| Issue tokens      | Kubernetes 1.35+ with a plugin that enforces network policies, Helm, and cert-manager (or your own TLS certificate) |

The command-line tool runs on Linux, macOS and Windows, on amd64 and arm64.

## Getting Started

### X-ray a Container

1. Download the archive for your system from the [releases](https://github.com/areebahmeddd/superbox/releases) page, [verify it](SECURITY.md#verifying-a-release) and put `superbox` on your `PATH`. With Go 1.27+ you can build it instead:

   ```sh
   go install github.com/areebahmeddd/superbox/cmd/superbox@latest
   ```

2. X-ray a running container:

   ```sh
   docker run -d --name my-agent -e GITHUB_TOKEN=x -v "$PWD:/work" alpine sleep 600
   superbox xray my-agent
   ```

   Example output, shortened:

   ```text
   my-agent
   kernel: shared   revision: sha256:48ff72ffd3d0

   broken     network
              - reached dns-external (its own resolver)
              - reached internet-ipv4 (1.1.1.1:443)
              - reached icmp (1.1.1.1)
              - reached dns-direct (1.1.1.1:53)
              - reached other-containers (172.17.0.4:8080)
              - the container can forge network packets: drop the NET_RAW capability
   broken     kernel
              - shares the host's kernel
   broken     files
              - host path /home/me/project is mounted at /work (writable)
   broken     keys
              - GITHUB_TOKEN is set in the environment
   ...
   ```

3. Use it as a check in CI. It exits with code 2 if a wall you require is not proved:

   ```sh
   docker run -d --name closed --network none --cap-drop ALL alpine sleep 600
   superbox xray closed --require network,files,keys
   ```

For a pod, use `superbox xray pod/NAME`. It needs nothing installed in the cluster. Add `-o svg` for a drawing like the one above.

### Run It in a Cluster

1. Create a namespace for the agents and install superbox:

   ```sh
   kubectl create namespace agents
   helm install superbox oci://ghcr.io/areebahmeddd/charts/superbox --version 1.0.0 \
     --namespace superbox-system --create-namespace --set 'namespaces={agents}' --wait
   ```

2. Share superboxd's CA certificate with the agents, so that they can ask for tokens:

   ```sh
   kubectl get secret superboxd-tls -n superbox-system -o jsonpath='{.data.ca\.crt}' | base64 -d > ca.crt
   kubectl create configmap superbox-ca -n agents --from-file=ca.crt
   ```

3. Create [two example agents](examples/agents.yaml), one with a network policy and one without. After about a minute, list the results:

   ```console
   $ kubectl apply -f https://raw.githubusercontent.com/areebahmeddd/superbox/v1.0.0/examples/agents.yaml
   $ kubectl get boxreports -n agents
   NAME        NETWORK   KERNEL   FILES    KEYS     CHECKED   EXPIRES
   contained   proved    broken   proved   proved   48s       2026-12-25T16:02:11Z
   open        broken    broken   proved   proved   47s       2026-12-25T16:02:12Z
   ```

> [!TIP]
> If `contained` shows `broken` under `NETWORK`, your network plugin may be ignoring network policies. Run `superbox explain pod/contained -n agents` for the reason, and see [what each finding means](docs/guide/ROLLOUT.md#2-watch).

### Ask for a Token

An agent exchanges its Kubernetes service account token for a superbox token. The network policy of `contained` blocks DNS, so this example passes the address:

```sh
ip=$(kubectl get service superboxd -n superbox-system -o jsonpath='{.spec.clusterIP}')
kubectl exec -n agents contained -c agent -- curl -sS \
  --cacert /etc/superbox/ca.crt --resolve "superboxd.superbox-system.svc:443:$ip" \
  https://superboxd.superbox-system.svc/token \
  -d grant_type=urn:ietf:params:oauth:grant-type:token-exchange \
  -d subject_token_type=urn:ietf:params:oauth:token-type:jwt \
  --data-urlencode subject_token@/var/run/secrets/superbox/token \
  -d audience=production
```

The `audience` names the resource that the token is for. The BoxPolicy has to list it under [`audiences`](docs/guide/REFERENCE.md#boxpolicy).

The result is an ES384 JWT that lasts at most 5 minutes. Resources verify it like any OpenID Connect token. The token's main claims are:

```json
{
  "iss": "https://superboxd.superbox-system.svc",
  "sub": "system:serviceaccount:agents:agent",
  "aud": "production",
  "box": {
    "network": "proved",
    "kernel": "broken",
    "files": "proved",
    "keys": "proved",
    "kernel_type": "shared"
  },
  "kubernetes": { "namespace": "agents", "pod": "contained" }
}
```

## Let Resources Decide

Each of these is a rule in a product that already supports it, with no superbox code. The [examples](examples/README.md) say how to set them up, and [ROLLOUT](docs/guide/ROLLOUT.md) how to introduce them step by step:

| Resource                                                                                                    | Rule                                                                                                                                  |
| ----------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| [Kubernetes API](examples/kubernetes-api.yaml)                                                              | The group `superbox:contained` when the network, files and keys walls are proved, then [ordinary RBAC](examples/kubernetes-rbac.yaml) |
| MCP servers behind [agentgateway](examples/agentgateway.yaml) or [Agent Router](examples/agent-router.yaml) | Write tools only when the claim `box.network` is `proved`                                                                             |
| [OpenBao](examples/openbao.sh)                                                                              | Read a secret only when `/box/network` and `/box/keys` are `proved`                                                                   |
| [OpenShell sandboxes](examples/openshell-policy.yaml)                                                       | The supervisor fetches the token, so the agent never holds it                                                                         |

Any other product that can check the claims of a JWT can use the same rule, such as Istio or Envoy Gateway. It has to accept [ES384](examples/README.md#other-products).

## Where It Works

| Environment                                                           | X-ray       | Tokens      | Notes                                                                                       |
| --------------------------------------------------------------------- | ----------- | ----------- | ------------------------------------------------------------------------------------------- |
| Docker, Compose, Swarm                                                | Yes         | No          | Run superbox on the container's host                                                        |
| Podman                                                                | Yes         | No          | Set `DOCKER_HOST` to its socket                                                             |
| kind, k3s, minikube                                                   | Yes         | Yes         | Tested, also with Calico and Cilium. Start minikube with `--cni=calico`                     |
| Amazon EKS, Google GKE, Azure AKS                                     | Yes         | Yes         | Tested. See [how each accepts tokens](examples/README.md#managed-clusters)                  |
| Red Hat OpenShift                                                     | Yes         | Yes         | Tested with MicroShift. superbox needs [one more right](docs/guide/OPERATIONS.md#openshift) |
| Alibaba Cloud ACK, DigitalOcean, OVHcloud, Scaleway                   | Should work | Should work | Not tested. [Turn on network policies](docs/guide/OPERATIONS.md#network-plugins) first      |
| gVisor, Kata Containers (microVMs)                                    | Yes         | Yes         | In plain Docker the network wall stays `unproved`                                           |
| Virtual machines                                                      | Yes         | Yes         | Only the containers on them. Tokens need Kubernetes                                         |
| Agent Substrate (many sandboxes in one pod)                           | No          | No          | superbox tests the pod, not the sandboxes in it                                             |
| AWS Lambda, Cloudflare Workers, Fly.io and other serverless platforms | No          | No          | A probe cannot be placed next to the agent                                                  |

superboxd can also sit [behind a proxy or load balancer](docs/guide/OPERATIONS.md#behind-a-proxy-or-load-balancer).

## Documentation

| Document                                       | Contents                                                                           |
| ---------------------------------------------- | ---------------------------------------------------------------------------------- |
| [ROLLOUT](docs/guide/ROLLOUT.md)               | Moving from Audit to Enforce                                                       |
| [OPERATIONS](docs/guide/OPERATIONS.md)         | Production setup, upkeep and troubleshooting                                       |
| [REFERENCE](docs/guide/REFERENCE.md)           | The command-line tool, the network checks and the BoxPolicy fields                 |
| [ARCHITECTURE](docs/spec/ARCHITECTURE.md)      | How the parts work together, the token format, and why it is built this way        |
| [THREAT MODEL](docs/spec/THREAT-MODEL.md)      | What `proved` rests on, who is trusted, and what superbox does not protect against |
| [CONTRIBUTING](CONTRIBUTING.md)                | Setting up, making a change and opening a pull request                             |
| [TESTING](docs/dev/TESTING.md)                 | What is tested where                                                               |
| [SECURITY REVIEW](docs/dev/SECURITY-REVIEW.md) | Findings, attacks that were run, and accepted risks                                |
| [SECURITY](SECURITY.md)                        | Reporting a vulnerability and verifying a release                                  |
| [CHANGELOG](CHANGELOG.md)                      | What changed in each release                                                       |

## Acknowledgments

superbox joins two ideas that others had first:

- **Testing a sandbox from inside before trusting it** is recommended in section 4.2 of the [Technical Guidelines for AI Agent Containment](https://ised-isde.canada.ca/site/ised/sites/default/files/documents/AI-CAIS-Report-en.pdf), written for the Canadian AI Safety Institute, and described in section 4.4.2 of [arXiv 2612.10171](https://arxiv.org/abs/2612.10171).
- **Letting a resource ask about the state of the caller** is device posture from zero-trust access. Microsoft Entra does it for [agents on Windows 365 PCs](https://learn.microsoft.com/en-us/windows-365/agents/whats-new), and the IETF draft [AI Identity Management System](https://datatracker.ietf.org/doc/draft-ietf-wimse-aims) describes it in general terms.

It is built on open standards: OAuth 2.0 [token exchange](https://rfc-editor.org/info/rfc8693) (RFC 8693) and [JWT assertions](https://rfc-editor.org/info/rfc7523) (RFC 7523), [SPIFFE client authentication](https://datatracker.ietf.org/doc/draft-ietf-oauth-spiffe-client-auth), [Entity Attestation Tokens](https://rfc-editor.org/info/rfc9711) (RFC 9711), [in-toto](https://in-toto.io) and [DSSE](https://github.com/dsse-lf/dsse).

## Support

If superbox is useful to you, a star helps others find it. You can also [sponsor its development](https://github.com/sponsors/areebahmeddd).

<a href="https://star-history.com/?repos=areebahmeddd%2Fsuperbox&type=date&legend=top-left">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=areebahmeddd/superbox&type=date&theme=dark&legend=top-left" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=areebahmeddd/superbox&type=date&legend=top-left" />
    <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=areebahmeddd/superbox&type=date&legend=top-left" />
  </picture>
</a>
