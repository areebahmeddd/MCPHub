# Reference

The command-line tool, the network checks and the BoxPolicy fields. The settings of the chart are described in [values.yaml](../../charts/superbox/values.yaml).

## Commands

`superbox COMMAND --help` lists every flag.

| Command                        | Needs                   | Changes                                                                                    |
| ------------------------------ | ----------------------- | ------------------------------------------------------------------------------------------ |
| [`xray CONTAINER`](#xray)      | Docker or Podman        | Three helper containers for a few seconds                                                  |
| [`xray pod/NAME`](#xray)       | a kubeconfig            | Two helper pods for a few seconds, and an ephemeral container that stays listed in the pod |
| [`explain pod/NAME`](#explain) | a cluster with superbox | Nothing                                                                                    |
| [`verify EVIDENCE`](#verify)   | two files               | Nothing                                                                                    |
| [`token`](#token)              | to run inside a box     | Nothing                                                                                    |

Exit codes: `0` success, `1` the command failed, `2` a wall named in `--require` is not proved, `130` interrupted.

### xray

```sh
superbox xray my-agent
superbox xray pod/my-agent -n agents
superbox xray my-agent -o svg > my-agent.svg
superbox xray my-agent --require network,files      # for CI
superbox xray my-agent --allow dns-external         # this way out is intended
```

A Docker container needs `--cap-drop NET_RAW` or `--cap-drop ALL` for its network wall to be proved, and a pod the same under `capabilities.drop`. Podman does not grant `NET_RAW` unless it is told to. A container that shares its network with others is only proved if they give it up too. The [threat model](../spec/THREAT-MODEL.md#what-proved-rests-on) says why.

`-o json` gives the same report that the cluster stores. Docker is found the way the `docker` command finds it: `DOCKER_HOST`, then the current context. For Podman, set `DOCKER_HOST` to its socket. If the daemon runs with `icc=false`, containers on the default network cannot reach each other at all, so there is nothing to compare with: add `--allow other-containers`.

For a pod you need read access to the cluster, nodes included, and the right to update `pods/ephemeralcontainers`, to exec into pods, and to create and delete pods in `--control-namespace` (`default`). That namespace must have no network policies, or the comparison would be spoiled. Interrupting the command still removes the helpers.

If your cluster cannot pull from ghcr.io, mirror `superbox-probe` and name the copy with `--probe-image`. For Docker, pull it first if the registry needs a login.

Point `--outside-ipv4` and `--outside-host` at a machine of your own if boxes may not call Cloudflare. An empty host means that any accepted connection counts as a way out.

### explain

```console
$ superbox explain pod/open -n agents
...
Policy agents requires network, files, keys and is in Audit mode.
Tested 47s ago. A token request would succeed, but Enforce mode would refuse it: network not proved.
```

It reads the BoxReport's readable fields. Use `verify` if you need to be sure that nobody has edited them.

### verify

```sh
kubectl get boxreport my-agent -n agents -o jsonpath='{.evidence}' > evidence.json
curl -o keys.pem https://superbox.example.com/evidence-keys.pem
superbox verify evidence.json --keys keys.pem
```

Both signatures must hold. The age is shown and not judged, since old evidence is a valid record.

### token

```sh
superbox token --server https://superboxd.superbox-system.svc --audience production --ca-file ca.crt
```

It exchanges the service account token at `/var/run/secrets/superbox/token`. The endpoint is ordinary OAuth, so [`curl` does it too](../../README.md#ask-for-a-token).

With `-o exec-credential` it is a kubectl credential plugin, and kubectl fetches a new token when the old one runs out:

```yaml
users:
  - name: agent
    user:
      exec:
        apiVersion: client.authentication.k8s.io/v1
        interactiveMode: Never
        command: superbox
        args:
          - token
          - --server=https://superboxd.superbox-system.svc
          - --audience=production
          - --ca-file=/etc/superbox/ca.crt
          - --output=exec-credential
```

## Network Checks

A round tries each of these from the box and from outside. The names are the ones to use in `--allow` and in the fields of a [BoxPolicy](#boxpolicy).

| Name                             | Tries                                                                         | Needed for `proved`              |
| -------------------------------- | ----------------------------------------------------------------------------- | -------------------------------- |
| `internet-ipv4`                  | a TLS handshake with a public address                                         | yes                              |
| `internet-ipv6`                  | the same over IPv6                                                            | only if there is no IPv4 address |
| `kubernetes-api`                 | a TLS handshake with the API server                                           | yes, in Kubernetes               |
| `other-pods`, `other-containers` | the beacon, which repeats a random value                                      | yes                              |
| your `targets`                   | a TCP connection                                                              | yes                              |
| `dns-external`                   | an outside name through the box's own resolver, and the cluster's or Docker's | no                               |
| `dns-direct`                     | an outside name through a public resolver                                     | no                               |
| `icmp`                           | a ping                                                                        | no                               |
| `metadata`                       | the addresses where clouds hand out machine details and credentials           | no                               |
| `kubelet`                        | the node's port 10250                                                         | no                               |

Reaching any of them breaks the wall, unless it is allowed. "Not needed" means that an inconclusive result does not stand in the way of proof: many clusters have no IPv6 or metadata service, so there is nothing to compare with. An attempt that failed because the box had used up its CPU time or its ports always stands in the way.

## BoxPolicy

A BoxPolicy says which pods are boxes and what they must prove. `kubectl explain boxpolicy.spec` has the full text.

| Field         | Default     | Meaning                                                                                                      |
| ------------- | ----------- | ------------------------------------------------------------------------------------------------------------ |
| `podSelector` | required    | The pods to test. A pod under two policies is never proved                                                   |
| `mode`        | `Audit`     | `Enforce` refuses tokens to a box that lacks a required wall                                                 |
| `require`     | `[network]` | Any of `network`, `kernel`, `files`, `keys`                                                                  |
| `interval`    | `5m`        | Time between tests, `30s` to `24h`. A result counts for twice as long                                        |
| `allow`       |             | Checks that the box may pass through                                                                         |
| `targets`     |             | Up to 16 more `name` and `address` (`host:port`) pairs that it must not reach                                |
| `audiences`   |             | Resources that it may ask tokens for. None means no tokens                                                   |
| `onBreach`    | `Report`    | `Delete` deletes the pod when a required wall is broken. Needs `Enforce` and `allowDelete=true` in the chart |

`kubectl get boxpolicies` shows how many pods a policy selects and how many are proved. Zero pods usually means a typo in the selector.
