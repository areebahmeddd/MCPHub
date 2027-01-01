# Threat Model

What `proved` rests on, who is trusted, and what superbox does not protect against.

## What `proved` Rests On

**Network.** A probe inside the box's network and superboxd outside it try the same destinations at the same moment. `proved` needs all of this:

- The probe reached nothing that `allow` does not name.
- The internet, the Kubernetes API, another pod and every entry in `targets` were all tried, and superboxd got through where the probe did not. If neither got through, nothing was learned and the wall is `unproved`.
- No container in the box can change its own network (`NET_ADMIN`, `SYS_ADMIN`, `SYS_MODULE`, an unmasked `/proc` or privileged), since it could hide a way out from the probe. This includes init containers, whose firewall rules stay behind.
- No container in the box has `NET_RAW`. Docker and Kubernetes grant it unless it is dropped, and a process that has it can answer the probe's connection attempts with forged refusals, so that an open network looks closed.
- The pod does not decide who may ping with the sysctl `net.ipv4.ping_group_range`, which could let the agent ping and not the probe.
- The pod does not share a process namespace, which would put the probe within the agent's reach.
- No socket of the host is mounted, not even in an init container, since a container runtime behind it could start a container that has no walls.

Destinations are addresses, not names, so a failed name lookup is never taken for a wall. Where it matters, the far end proves itself with a certificate or by repeating a random value, so a proxy that answers for everyone is not taken for a way out. The probe sends its packets with the highest hop limit, since the box could hide a way out by lowering the default. Outside names, the clouds' metadata and credential addresses, ping, IPv6 and direct DNS are tried as well: reaching one breaks the wall, but an inconclusive result does not block proof, unless the box had used up its CPU time or its ports. The outside name is asked of the cluster's own name server too, because the box may be able to edit its `resolv.conf`.

**Kernel.** The probe reads the kernel's boot ID and version. The same boot ID as the node means a shared kernel. Settings that reach past the container, such as host namespaces, dangerous capabilities or seccomp set to `Unconfined`, break the wall on any kernel.

**Files and keys.** These are read from the pod's settings, not tested. The files wall looks at `hostPath` volumes and privileged containers, which can mount the node's disks. The keys wall looks at Secrets, service account tokens, certificates issued to the pod, the Secrets Store CSI driver and environment variables that are named like credentials.

**When it ends.** Proof is tied to a hash of the pod, its containers, the network policies that select it and the box policy. A change to any of them, a restart or the passing of twice the policy's interval ends it, normally within a second of superboxd hearing of it. A token that was issued before lasts at most 5 minutes and never longer than its proof was meant to.

## Who Is Trusted

| Party                                                            | Trusted?                                                                                                                                                |
| ---------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| The agent, and anything it runs                                  | No. It cannot see, reach or restart the probe, and never handles evidence                                                                               |
| People who may create pods in a box namespace                    | No. They can create boxes, but not proof for them                                                                                                       |
| People who may edit BoxReports                                   | No. Tokens are issued from signed evidence only, and an admission policy lets nobody but superboxd write a report, so an earlier one cannot be put back |
| People who may patch `pods/status`                               | Not for tokens. They could fake the `Contained` condition, so a readiness gate relies on them                                                           |
| People who may edit BoxPolicies                                  | **Yes**, for that namespace. They choose what counts as allowed, and `targets` shows them which addresses superboxd can reach                           |
| People who may label pods, with `spiffe.enabled`                 | **Yes**, for all box namespaces. The label says which pod a SPIFFE ID stands for, so they could point it at another pod or block its tokens             |
| Readers of the Secret `superboxd-keys`, cluster admins, the node | **Yes**, fully. There is no hardware attestation, so superbox is only as honest as the cluster it runs in                                               |

superboxd may exec into pods and add ephemeral containers to them, but only in the namespaces it is installed for. Whoever controls it can therefore reach what those pods hold, their Secrets included, and can sign any proof. Guard its namespace like that of an admission webhook.

## Limits

superbox does not protect against the following.

### What a Token Cannot Prevent

- **Credentials that go around it.** An old API key, a saved login or a cloud role on the node works with or without a proved box. Remove them.
- **Misuse of allowed access.** A contained agent can still do something harmful that its token permits.
- **Anything already allowed.** Every entry in `allow` is a way out. An allowed DNS resolver can carry data in the names it is asked for.
- **An agent that is still running.** A refused token does not stop a process. Use `onBreach: Delete`, and make resources drop long connections.
- **A stolen token.** Tokens are bearer tokens and work for whoever holds them until they expire. With OpenShell the agent never holds one.

### What a Round Does Not See

- **Paths it did not try.** A round tries a fixed list of destinations. A rule that lets a box reach one other address on the internet is not noticed unless `targets` names that address. Nor does a round look for a proxy or another machine that the box may reach and that passes traffic on.
- **Rules for single processes.** The probe shares the pod's network, not the agent's process. A service mesh or a tool that treats processes in one pod differently may let the agent through and not the probe.
- **Sandboxes inside a pod.** Some platforms, such as [Agent Substrate](https://github.com/agent-substrate/substrate), run several agents in one pod, each in a sandbox with a network of its own. The probe tests the pod, so its result says nothing about those sandboxes.
- **Connections that are already open.** A round opens new connections. Whether a network policy also cuts existing ones is [up to the plugin](https://kubernetes.io/docs/concepts/services-networking/network-policies#networkpolicy-s-impact-on-existing-connections). With some plugins a new pod is open at first, and a connection made then [keeps working](https://github.com/kubernetes-sigs/kube-network-policies/issues/452). See [network plugins](../guide/OPERATIONS.md#network-plugins) and recreate a pod after tightening its policy.
- **A name server that the box hides.** If a pod with `dnsPolicy: Default`, or a container on Docker's default network, edits its `resolv.conf`, a round no longer knows which name server it had.
- **The moment before a test.** A box runs for some seconds before its first result, and an opening the plugin causes by itself, without any change to the pod or its policies, is found at the next interval. Rules in a network plugin's own resources, such as CiliumNetworkPolicy, are not watched and are also found at the next interval.
- **An agent that jams the test.** One that is already hostile when a round runs can use up CPU or bandwidth to make attempts fail. A probe that got no CPU time or no free port says so and proves nothing, but flooding the network is not detected and can make an open way out look closed for that round.

A closed box can also be called `broken`. A proxy that accepts every connection, in a sidecar or at an internet provider, makes `metadata`, `kubelet` and plain TCP `targets` look reachable.

### What the Settings Do Not Show

- **Credentials it cannot recognize.** It does not search files, images or the contents of ConfigMaps, and it does not know other CSI drivers that deliver secrets. A Secret that an init container copies into a shared volume is not seen either.
- **Volumes with the host behind them.** A PersistentVolumeClaim is not followed to its volume, which may be a directory on the node. A host's socket is recognized by a path that ends in `.sock`. If a directory above it is mounted, such as `/run`, only the files wall says so. In Docker, a volume from a plugin is not followed either.
- **The kernel itself.** `proved` for gVisor or a VM means that it is in use, not that it has no bugs. A VM is the stronger of the two, and a resource can insist on one with `box.kernel_type == "vm"`.

### Docker and Podman

For Docker and Podman there is only the X-ray: no tokens.

- It cannot see the network of gVisor or Kata containers and reports it as `unproved`.
- Docker does not say which secrets a Swarm service was given, so its keys wall is never `proved`. A secret that Compose copies to a path outside `/run/secrets` is not found either.
- A device of the host makes the files wall `unproved`, because Docker does not say which devices are disks.
- A container that shared the network and was then removed is not seen, although its firewall rules stay behind. One that has only exited is. Nor does Docker keep a record of `docker exec --privileged`, which can change a box's network.
- Podman lets nothing from outside join a pod, so a container in one cannot be tested. Nor does Podman say which paths were unmasked in a container that was created through its API.
- A box on a network of its own, even an `--internal` one, still reaches the other containers there and the host's address on it. `other-containers` tries a container on the default network.

### Exposure of superboxd

- **Floods.** superboxd limits connections and what each can hold in memory. A network policy closes its health port, which has no such limit, so that depends on a [plugin that enforces policies](../guide/OPERATIONS.md#network-plugins). A box that keeps all connections busy keeps others from getting tokens, and resources from loading keys, for as long as it goes on. Testing continues.
- **Metrics.** Anyone who can reach port 8080 of superboxd can read its metrics, which name namespaces and count boxes, but no pods.
- **Plain HTTP.** With `service.http=true`, tokens cross the cluster network unencrypted. Use it only if callers cannot trust superboxd's certificate.

## Cryptography

- Tokens: ES384, which every resource in the examples accepts. It is not quantum safe. Kubernetes accepts tokens signed with ML-DSA from version 1.38 (before that, only RSA and ECDSA). Older API servers can reject an issuer altogether if it publishes a key of a kind they do not know. The short life of a token limits the damage if it is stolen, but it does not protect against a broken signing key.
- Evidence: an [in-toto](https://in-toto.io) statement in a [DSSE](https://github.com/dsse-lf/dsse) envelope, signed with both ECDSA P-384 and the post-quantum ML-DSA-87 ([FIPS 204](https://csrc.nist.gov/pubs/fips/204/final)). Both must verify, so an audit record can still be trusted if one of the two is broken. No standard says how to use ML-DSA with DSSE. superbox signs the usual DSSE bytes directly, without hashing them first, so other tools may only be able to check the ECDSA half.
- Tokens and evidence use separate keys. All keys come from Go's standard library and are stored unencrypted in a Kubernetes Secret, so turn on encryption at rest. There is no KMS or HSM support.

To report a vulnerability, see [SECURITY.md](../../SECURITY.md).
