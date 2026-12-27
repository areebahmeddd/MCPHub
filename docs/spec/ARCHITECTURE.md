# Architecture

How superbox is built, and why. It tests a running sandbox, signs the result, and issues a token that lets resources act on it. The [threat model](THREAT-MODEL.md) says what that result can and cannot promise. The [acknowledgments](../../README.md#acknowledgments) say where the idea comes from.

## Components

```mermaid
flowchart LR
    subgraph boxes["namespace with boxes"]
        A[agent container]
        P["probe<br/>(ephemeral container)"]
        R[(BoxReport<br/>signed evidence)]
        BP[(BoxPolicy)]
    end
    subgraph system["superbox-system"]
        S["superboxd<br/>2 replicas, one of them tests"]
        N[beacon]
        K[(Secret<br/>signing keys)]
    end
    S -- "1 exec: try these" --> P
    P -. "2 tries to get out" .-> N
    S -- "3 sign" --> R
    A -- "4 who I am" --> S
    S -- "5 token" --> A
    A -- "6 request + token" --> X[Kubernetes API, MCP gateway, secret store]
    X -- "public keys" --> S
```

| Component        | Runs where                                  | Job                                                                                                          |
| ---------------- | ------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| `superbox`       | your machine or CI                          | X-ray one container or pod, explain a report, verify evidence, fetch a token                                 |
| `superboxd`      | the cluster                                 | Tests every box that a [BoxPolicy](../guide/REFERENCE.md#boxpolicy) selects, signs the result, issues tokens |
| `superbox-probe` | inside the box's network, and as the beacon | Makes the attempts. Knows nothing about policies or verdicts                                                 |

The probe and superboxd run the same code in `internal/probe` at the same moment. superboxd is the _control_: an attempt that fails in the box only counts as blocked if it worked from outside.

## A Round

1. The controller reads the pod, its policies and its earlier evidence, and computes the _revision_: a hash of the pod's spec, addresses and container starts, the network policies that select it and its BoxPolicy.
2. It waits until the revision has stayed the same for `probe.settle`, so that the network plugin has caught up.
3. It adds the probe if the pod has none, and runs it with a random nonce while trying the same targets itself.
4. It reads everything again, straight from the API server. If the revision has changed, the result is thrown away.
5. `internal/box` turns both sets of results into a verdict per wall.
6. The verdict goes into an [in-toto](https://in-toto.io) statement, is signed and is stored in the BoxReport. The pod gets the condition `superbox.1mindlabs.org/Contained`.

A round that settles nothing, such as during an outage, neither renews nor removes earlier proof. It runs out by itself after twice the interval.

## A Token Request

1. The caller uses a [token exchange](https://rfc-editor.org/info/rfc8693), or client credentials with a [JWT assertion](https://rfc-editor.org/info/rfc7523). Either way it presents a service account token bound to its pod, checked with a [TokenReview](https://kubernetes.io/docs/reference/kubernetes-api/definitions/token-review-v1-authentication), or a [SPIFFE](https://spiffe.io) JWT-SVID, checked against the trust bundle. RFC 7523 wants the audience of an assertion to be the server itself, so set `audience` in the chart to the issuer if you need to follow it to the letter.
2. superboxd finds the one pod behind it, and the one BoxPolicy that selects that pod.
3. It verifies the signature on the evidence, the pod's UID and the expiry, and computes the revision again. If one of them does not match, every wall is `unproved`.
4. In `Enforce` mode an unmet requirement is refused. Otherwise the token says what was found.

A refusal is an OAuth error with status 400, or 401 for `invalid_client`:

| Error                                     | Meaning                                                                                                |
| ----------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `invalid_request`                         | The request is malformed or, in a token exchange, the caller's token is not valid or not that of a box |
| `invalid_client`                          | The same about the caller's token, in a client credentials request                                     |
| `invalid_target`                          | The policy does not list the audience, or the box does not hold its required walls                     |
| `unsupported_grant_type`, `invalid_scope` | Only the two grant types above exist, and there are no scopes                                          |

Every replica issues tokens, from its cache. Only the leader tests.

### The Token

An ES384 JWT with the usual `iss`, `sub`, `aud`, `iat`, `nbf`, `exp` and `jti`, and:

| Claim                                                | Value                                                   |
| ---------------------------------------------------- | ------------------------------------------------------- |
| `eat_profile`                                        | `tag:superbox.1mindlabs.org,2026:box/v1`                |
| `box.network`, `box.kernel`, `box.files`, `box.keys` | `proved`, `unproved` or `broken`                        |
| `box.kernel_type`                                    | `shared`, `gvisor`, `vm` or `unknown`                   |
| `box.revision`, `box.checked_at`                     | what was tested and when, absent without valid evidence |
| `kubernetes.namespace`, `.pod`, `.pod_uid`           | the box                                                 |

This table is the profile. Find the key by `kid` in `/keys`. A token is fresh until `exp`, which is at most 5 minutes away and never later than the evidence allows. Compare `box.checked_at` with the clock to ask for more. Treat any value other than `proved`, including one that is missing or unknown, as not proved.

## Packages

| Package               | Knows about                                                                               |
| --------------------- | ----------------------------------------------------------------------------------------- |
| `api/v1alpha1`        | The two resources and the report format                                                   |
| `internal/probe`      | Connection attempts. No judgment                                                          |
| `internal/box`        | Judgment. No I/O, no Kubernetes, no Docker                                                |
| `internal/docker`     | X-ray of a container                                                                      |
| `internal/kube`       | Reading pods, adding and running the probe, the revision, which policy and evidence apply |
| `internal/controller` | When to test, what to publish                                                             |
| `internal/evidence`   | Signing and verifying the statement                                                       |
| `internal/keys`       | Creating, storing and replacing keys                                                      |
| `internal/token`      | Who is asking, and the HTTP endpoints                                                     |
| `internal/render`     | Text and SVG output                                                                       |

## Decisions

| Decision                                                                                                       | Why                                                                                                     |
| -------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| The probe is an [ephemeral container](https://kubernetes.io/docs/concepts/workloads/pods/ephemeral-containers) | It joins the network of a pod that is already running, without a webhook, a restart or root on the node |
| A round is an `exec`                                                                                           | The probe listens on nothing, so the agent cannot talk to it                                            |
| The control tries at the same time                                                                             | A failed attempt alone does not tell a wall from an outage                                              |
| Each wall has one of three verdicts                                                                            | A resource can decide with a one-line rule                                                              |
| Signed evidence is stored in the cluster                                                                       | Any replica can issue tokens without a database, and reports can be kept and checked offline            |
| Reports are not trusted, their signature is                                                                    | Many people may edit custom resources                                                                   |
| Tokens are plain JWTs, served with OpenID Connect discovery                                                    | API servers, gateways and secret stores can already check them, without a plugin                        |
| A token's lifetime of 5 minutes is fixed                                                                       | A token cannot be taken back, so this limits how long one can outlive its proof                         |
| Tokens use ES384, evidence also ML-DSA-87                                                                      | See [Cryptography](THREAT-MODEL.md#cryptography)                                                        |
| No plugin system                                                                                               | There are two platforms, and each is one package                                                        |

## Left Out on Purpose

- **Tokens for plain Docker.** Whoever controls the Docker host could forge them, so they would prove nothing.
- **Binding tokens to a key (DPoP, mTLS).** The resources in the examples do not check it. Tokens are short-lived instead.
- **Telling resources early that proof has ended (CAEP).** Same reason. A resource learns it when the token runs out.
- **Hardware attestation.** It would remove the need to trust the platform's operator, and is a different project.
- **Watching the rules of particular network plugins.** The retest after `interval` covers all of them.
