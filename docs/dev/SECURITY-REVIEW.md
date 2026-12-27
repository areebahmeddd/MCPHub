# superbox: Security Review (v1.0.0)

What a review of the whole project found, how each finding was closed, and which limits remain. A Claude security agent, which is an AI, did the review, so it does not replace an independent audit. To report a problem, see [SECURITY](../../SECURITY.md).

## 1. Scope and Method

|                 |                                                                                                                                                           |
| --------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Version         | superbox 1.0.0                                                                                                                                            |
| Date            | 2026-12-27                                                                                                                                                |
| Model           | Claude Opus 5.6                                                                                                                                           |
| Code in scope   | `api/`, `cmd/`, `internal/`, `charts/`, `examples/`, `scripts/`, `.github/`, `Dockerfile`                                                                 |
| Source of truth | [ARCHITECTURE](../spec/ARCHITECTURE.md) for the decisions, [THREAT-MODEL](../spec/THREAT-MODEL.md) for who is trusted and for the limits already accepted |

**Reference sources.**

| Area                 | Checked against                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| -------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Verdict on Linux     | The Linux manual pages on capabilities, namespaces and raw sockets; the kernel's own behavior                                                                                                                                                                                                                                                                                                                                                                                          |
| Kubernetes           | NetworkPolicy, ephemeral containers, bound tokens and TokenReview, structured authentication, ValidatingAdmissionPolicy; the source of containerd and controller-runtime                                                                                                                                                                                                                                                                                                               |
| Docker and Podman    | The Docker Engine API and Moby's source; Podman's compatible API and its source                                                                                                                                                                                                                                                                                                                                                                                                        |
| Tokens               | [RFC 6749](https://rfc-editor.org/info/rfc6749), [RFC 7519](https://rfc-editor.org/info/rfc7519), [RFC 7523](https://rfc-editor.org/info/rfc7523), [RFC 8693](https://rfc-editor.org/info/rfc8693), [RFC 8725](https://rfc-editor.org/info/rfc8725), [RFC 9711](https://rfc-editor.org/info/rfc9711); [OpenID Connect Discovery](https://openid.net/specs/openid-connect-discovery-1_0.html); the [SPIFFE JWT-SVID](https://spiffe.io/docs/latest/spiffe-specs/jwt-svid) specification |
| Signatures           | [FIPS 186-5](https://csrc.nist.gov/pubs/fips/186-5/final), [FIPS 204](https://csrc.nist.gov/pubs/fips/204/final), the [DSSE](https://github.com/dsse-lf/dsse) and [in-toto](https://in-toto.io) specifications, Go's [`crypto`](https://pkg.go.dev/crypto) documentation                                                                                                                                                                                                               |
| Clouds and resources | The official documentation of EKS, GKE, AKS, OpenShift, agentgateway, OpenBao and OpenShell, and each of them running                                                                                                                                                                                                                                                                                                                                                                  |

**Method.** Four passes, each verified before anything was changed:

1. Each invariant was traced from its source to its last use, in code and in a test.
2. Every way for a box, a neighbor or an operator to get a false `proved` was looked for in the platform's documentation and source, then tried on the real platform.
3. The whole system was run on real clusters and hosts, with an open box asking for tokens throughout.
4. Fresh instances of the model, which were not told the reasoning, tried to break the result.

**Attackers.** The agent in the box is hostile and controls everything its container controls. Other users of the cluster can create pods, edit policies or patch status in their own namespace. Callers of the token service are anonymous until proven otherwise. The kernel, the container runtime, the network plugin, the cluster's administrators and superbox's own namespace are [trusted](../spec/THREAT-MODEL.md#who-is-trusted).

## 2. Summary

The design is sound. Verdicts, evidence and tokens do what the docs say, and in `Enforce` mode no open box got a token in any test, including while superboxd was killed, drained and stripped of its keys.

The review did find ways to a false `proved`, the worst thing superbox can say. Almost all had one cause: the platform reports a setting that is not in force, or does not report one that is. Most were in the X-ray of containers, because Docker and Podman each describe settings in their own way. That is also where another one is most likely. The serious ones:

- a box could hide the name server through which it sent data out (SB-01)
- a box could use up its ports, so that the probe could not find the way out it kept open (SB-15)
- a capability dropped as `CAP_NET_RAW` was not dropped, and superbox believed that it was (SB-02)
- a low hop limit, an unmasked `/proc`, Podman's name for gVisor, and a neighbor in the same network could each hide a way out (SB-03 to SB-06)
- a device, a volume or a secret that Docker or Podman describes in its own way was missed by the files and keys walls (SB-09, SB-11, SB-14)
- one box could stop superboxd by filling its memory (SB-07)

| Severity | Findings |
| -------- | -------- |
| Critical | 2        |
| High     | 9        |
| Medium   | 4        |
| Low      | 1        |

**Attacks and failures that were run.**

| What was done                                                                | Outcome                                                                                 |
| ---------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| An open box asks for tokens while superboxd is killed and loses its keys     | No token in about 8,000 requests                                                        |
| A report is edited, its signature altered, another box's evidence copied in  | Refused, also when written with superboxd's own rights                                  |
| 2,500 connections with huge headers at the token port                        | 61 MB of memory, no restart. Another box waited 5 seconds for its token                 |
| The leader is killed, a node is drained, superbox is upgraded with 102 boxes | No box lost its proof, except those that had to move, which were tested again           |
| superboxd is away for longer than proof lasts                                | No proof valid at the end. All proved again within a minute of its return               |
| The signing keys are deleted                                                 | Old evidence is worthless after the restart. All proved again within about 40 seconds   |
| A box without a CPU limit starves its node                                   | Rounds are inconclusive, which is the safe direction. Earlier proof lasts until it ends |
| A box runs behind an Istio sidecar                                           | Never `proved`, however closed it is                                                    |
| An admission policy refuses the probe                                        | Never `proved`. The event on the pod says why                                           |
| New boxes connect outward from their first moment, EKS strict mode           | Nothing got through. In the default mode, new pods are open for 2 to 3 seconds          |
| superboxd is restarted while its keys are fetched through an AWS ALB         | One request in 130 failed, and the other replica answered the rest                      |

## 3. Findings by Area

Every finding is fixed. **What holds** says how, and names the test that proves it.

### 3.1 Probe and Network Wall

| ID    | Sev      | Risk                                                                                                                                                                                                                      | What holds                                                                                                                                                              |
| ----- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| SB-01 | Critical | A box edits its `resolv.conf` and so hides the name server that still answers. DNS carries data out while the network is `proved`                                                                                         | A round also asks the cluster's name server, those in `dnsConfig` and Docker's. `TestHiddenResolverIsFound`, `TestEveryResolverCountsForOneCheck`, `TestResolvers`      |
| SB-15 | Critical | A box holds all of its UDP ports or ping sockets and keeps one for itself. The probe gets none, which was read as a blocked attempt or passed over, so the network was `proved` with DNS or ping open. It needs no rights | An attempt that finds no port, or gets no CPU time, prevents proof, also an optional one. `TestUsedUpPortsProveNothing`, `TestNetwork`                                  |
| SB-03 | High     | A box lowers the default hop limit, so that the probe's packets die on the way and those of the agent do not                                                                                                              | The probe sets its own hop limit. `TestXrayContainer`                                                                                                                   |
| SB-10 | Medium   | A box that keeps failing is tested again at once and holds up the others. After an outage, boxes stay unproved for a whole interval                                                                                       | One schedule for each box. A failed round is repeated after 0.5 to 30 seconds, an undecided one after 30 seconds up to the interval, doubling each time. `TestSchedule` |

**Checked and sound.** An attempt counts as blocked only if superboxd's own attempt at the same moment got through. The beacon has to repeat a random value of the round, so a proxy that accepts everything does not pass for it. A probe that is starved of CPU time or stopped is inconclusive. Output that does not parse is never a result.

### 3.2 Settings of the Box

| ID    | Sev    | Risk                                                                                                                                                                                               | What holds                                                                                                                                        |
| ----- | ------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| SB-02 | High   | containerd ignores a drop written as `CAP_NET_RAW`. The box keeps a power that can forge results                                                                                                   | A drop in that form does not count. `TestNetworkNeedsNetRawDropped`                                                                               |
| SB-04 | High   | An unmasked or writable `/proc` lets a box change its own network. It was missed in init containers, for lists set through Docker's API, and for Podman's `unmask`                                 | Each makes the network `unproved`. `TestSettings`, `TestReportReadsSettings`, `TestAskPodman`                                                     |
| SB-05 | High   | Podman calls every runtime `oci`, so a gVisor container was `proved` although the probe cannot see into it                                                                                         | Podman is asked for the real runtime and capabilities. `TestAskPodman`                                                                            |
| SB-06 | High   | A container that shares the box's network forges results for it: through a chain of containers, by path, or by setting firewall rules and exiting. One that shares its processes reaches the probe | Every container in the same network counts, running or exited. An unknown owner makes the network `unproved`. `TestNeighbors`                     |
| SB-09 | High   | The files wall missed privileged containers, host directories and disks behind Docker volumes, and Podman boxes that run from a host directory. The kernel wall missed devices passed to a microVM | Each breaks its wall. `TestOnHost`, `TestFilesAndKeys`                                                                                            |
| SB-11 | High   | The keys wall missed secrets of Compose, Swarm and Podman                                                                                                                                          | Those of Compose and Podman break it. Docker does not show those of Swarm, so there it is `unproved`. `TestSecretsOfDocker`, `TestCopiedSecret`   |
| SB-14 | High   | A container that was given a disk of the host, with `--device` or through CDI, can read all of it, but the files wall was `proved`, because nothing was mounted                                    | Docker does not say which devices are disks, so any device makes the files wall `unproved`. It breaks the kernel wall as well. `TestFilesAndKeys` |
| SB-16 | Medium | A pod sets `net.ipv4.ping_group_range` so that its own group may ping and the probe may not. Where the plugin lets ping out, the network was `proved` all the same                                 | A range other than everyone makes the network `unproved`. `TestReportReadsSettings`                                                               |

**Checked and sound.** The revision covers the pod and its containers, the box policy and every network policy that applies. Rules in a plugin's own resources are [not among them](../spec/THREAT-MODEL.md#what-a-round-does-not-see). A change during a round discards the round. Evidence from another pod, an earlier pod of the same name or an earlier configuration is worth nothing.

### 3.3 Tokens, Keys and Evidence

| ID    | Sev    | Risk                                                                                                            | What holds                                         |
| ----- | ------ | --------------------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| SB-08 | Medium | Tokens and evidence were signed with P-256, whose strength is [in doubt](https://words.filippo.io/nsa-advisory) | P-384 with SHA-384 throughout, so tokens are ES384 |

**Checked and sound.** Evidence needs both an ECDSA P-384 and an ML-DSA-87 signature, and two of one kind do not pass for both. A token never outlives its evidence and lasts at most 5 minutes, or 30 seconds without usable evidence. A caller is known by a service account token bound to a living pod by UID, or by a JWT-SVID from one trust domain, in both cases for a single audience. A refusal does not say which wall failed. A new key is published for 1 hour before it signs, and a replaced one for as long as the longest evidence lives. Discovery, the key set and the answers follow their specifications.

### 3.4 Service and Exposure

| ID    | Sev    | Risk                                                                                                                                  | What holds                                                                                                                                                   |
| ----- | ------ | ------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| SB-07 | High   | One box fills superboxd's memory with large headers or many connections, on the token port or the metrics port. Testing stops for all | Connections, headers, bodies and times are limited on both, well below the memory limit. A network policy closes the health port. Tested with a flood on GKE |
| SB-12 | Medium | Boxes that could not be tested were missing from the metrics, and no alert noticed that testing had stopped                           | They count as unproved, and an alert covers a missing leader. `TestUntestedBoxesAreCounted`                                                                  |
| SB-13 | Low    | The admission policy for reports also blocked harmless updates, such as those of the garbage collector                                | Others may change the metadata of a report, never its findings, expiry or evidence. `TestForgedReportIsIgnored`                                              |

**Checked and sound.** superboxd's rights fit what it does: it may look at and enter pods in the namespaces on its list, and delete them only where the chart allows that. Text from the cluster is cleaned before it reaches a terminal or an SVG. No key, token or credential appears in a log, a report or an event.

### 3.5 Supply Chain

No findings. Actions are pinned by commit and modules by checksum. Workflow permissions are the least that work. A release runs the same CI jobs as a pull request before it publishes anything. Images hold one static binary and run without root. `govulncheck` finds nothing.

## 4. Decisions

- **The health port has no connection limit.** A full one would make the kubelet restart superboxd. A network policy closes the port instead.
- **No limit for each caller's address.** Behind a proxy, all callers share one.
- **A container in a Podman pod is an error, not a verdict.** Podman lets nothing from outside join a pod.
- **An exited container whose network owner is gone is not counted.** Its rules went with that network, and old leftovers would make every box `unproved`.

## 5. Limitations and Accepted Risks

The [threat model](../spec/THREAT-MODEL.md#limits) lists what superbox does not protect against. These looked like defects and are intended:

| What looks wrong                                                      | Where it is explained                               |
| --------------------------------------------------------------------- | --------------------------------------------------- |
| An open box gets a token in `Audit` mode                              | [ROLLOUT](../guide/ROLLOUT.md#2-watch)              |
| On EKS, the node's own kubelet stays reachable from a closed box      | [ROLLOUT](../guide/ROLLOUT.md#2-watch)              |
| `Contained` stays true while all of superboxd is down                 | [OPERATIONS](../guide/OPERATIONS.md#outages)        |
| Boxes on OpenShift stay untested until superboxd gets one more right  | [OPERATIONS](../guide/OPERATIONS.md#openshift)      |
| AWS load balancers and API Gateway cannot check the tokens themselves | [Examples](../../examples/README.md#other-products) |

## 6. Checks Run

| Check                                                                                                 | Result    |
| ----------------------------------------------------------------------------------------------------- | --------- |
| Unit tests on Linux with `-race`, on Windows and on macOS                                             | Pass      |
| `golangci-lint`, `helm lint`, `govulncheck`, `deadcode`, Prettier                                     | Clean     |
| `make generate`, `go mod tidy`                                                                        | No change |
| End-to-end suite on kindnet, Calico and Cilium, and on Kubernetes 1.33 to 1.38                        | Pass      |
| Docker, Podman (with and without root, with gVisor) and Swarm                                         | Pass      |
| EKS (also strict mode, Fargate and an ALB), GKE with gVisor, AKS with Kata, k3s, minikube, a plain VM | Pass      |
| OpenShift 5.0 as MicroShift, with kindnet and not its usual OVN-Kubernetes                            | Pass      |
| Tokens from each cloud at one gateway, and at the API servers of EKS and AKS                          | Pass      |
| agentgateway, OpenBao, OpenShell and cert-manager, with the examples as written                       | Pass      |
| The whole release workflow: images, chart, archives, checksums, SBOMs and provenance                  | Pass      |
