# Examples

How to make a resource ask for proof, with rules that each product already supports.

Start with [Getting Started](../README.md#run-it-in-a-cluster), which installs superbox and creates the agents. Then pick the resource that you want to protect. All examples use the audience `production` and the issuer `https://superbox.example.com`. Replace that address with your own `issuer`.

| File                                                                                             | What it shows                                                         |
| ------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------- |
| [agents.yaml](agents.yaml)                                                                       | A BoxPolicy and two agents, one with a network policy and one without |
| [kubernetes-api.yaml](kubernetes-api.yaml), [kubernetes-rbac.yaml](kubernetes-rbac.yaml)         | The Kubernetes API lets only a proved box change deployments          |
| [agentgateway.yaml](agentgateway.yaml)                                                           | An MCP server whose write tools need a proved network wall            |
| [agent-router.yaml](agent-router.yaml)                                                           | The same rules in Agent Router                                        |
| [openbao.sh](openbao.sh)                                                                         | A secret that only a proved box can read                              |
| [openshell-policy.yaml](openshell-policy.yaml), [openshell-profile.yaml](openshell-profile.yaml) | OpenShell sandboxes that get their token without the agent seeing it  |

## Agents

`agents.yaml` creates the namespace `agents`, a BoxPolicy in `Audit` mode, and two pods that differ only in the network policy that applies to them. Both mount the ConfigMap `superbox-ca`, which holds the CA of superboxd's certificate.

## Kubernetes API

1. The API server usually cannot resolve cluster names, so make the address of the Service the issuer and put it on the certificate:

   ```sh
   ip=$(kubectl get service superboxd -n superbox-system -o jsonpath='{.spec.clusterIP}')
   helm upgrade superbox oci://ghcr.io/areebahmeddd/charts/superbox --version 1.0.0 -n superbox-system --reuse-values \
     --set issuer=https://$ip --set service.clusterIP=$ip --set "tls.certManager.ipAddresses={$ip}"
   ```

2. Put that address into `kubernetes-api.yaml`. If the certificate comes from a private CA, add the CA under `issuer.certificateAuthority`.
3. Save the file on the control plane and pass it to the API server as `--authentication-config`. The API server picks up later changes by itself.
4. Apply `kubernetes-rbac.yaml`. It lets the group `superbox:contained` change deployments in the namespace `production`.
5. Let the box reach the API server: add it to the box's network policy, and `allow: [kubernetes-api]` to its BoxPolicy. Without the second, a way to the API server breaks the network wall.

Bind your own roles to that group too, not to a user: being in the group is the proof.

The file cannot be combined with the API server's `--oidc-*` flags. Move those settings into it as another entry under `jwt`.

### Managed Clusters

You cannot pass that file to the API server of a managed cluster, but some services accept an issuer in another way. It needs a public address and a publicly trusted certificate.

| Service               | How                                                                                                                                                                                                                                        |
| --------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Amazon EKS            | [Associate an OIDC identity provider](https://docs.aws.amazon.com/eks/latest/userguide/authenticate-oidc-identity-provider.html), as below                                                                                                 |
| Azure AKS             | [Structured authentication](https://learn.microsoft.com/en-us/azure/aks/external-identity-provider-authentication-configure), a preview feature. It takes the mappings of `kubernetes-api.yaml`, but every name must start with `aks:jwt:` |
| OVHcloud              | [An OIDC provider](https://docs.ovhcloud.com/en/guides/public-cloud/containers-orchestration/managed-kubernetes/configure-oidc-provider), like EKS. Set the signing algorithm to `ES384`                                                   |
| Google GKE and others | Enforce at a gateway, such as agentgateway                                                                                                                                                                                                 |

> [!IMPORTANT]
> EKS and OVHcloud cannot read the claims under `box`. There, having a token has to be the proof, so every BoxPolicy that lists the audience must be in `Enforce` mode. In `Audit` mode an open box gets a token too.

On EKS:

```sh
aws eks associate-identity-provider-config --cluster-name my-cluster --oidc \
  identityProviderConfigName=superbox,issuerUrl=https://superbox.example.com,clientId=production,usernameClaim=sub,usernamePrefix=superbox:
```

Then bind roles to the user `superbox:system:serviceaccount:agents:agent`, which stands for the service account `agent` in the namespace `agents`.

## agentgateway

1. Create the namespace `production`, which the MCP server may edit.
2. Apply `agentgateway.yaml`, which creates the namespace `tools`.
3. Create the ConfigMap `superbox-ca` in `tools`, as in [Getting Started](../README.md#run-it-in-a-cluster). The gateway starts once it exists. If superboxd's certificate is public, remove the volume and `SSL_CERT_FILE` instead.
4. Point your MCP client at `http://agentgateway.tools.svc:3000`.

Any box may look at the pods of `production`. The other tools need a box whose network wall is proved. A box with a network policy also needs a rule that lets it reach port 3000 in `tools`.

## Agent Router

1. Install [Envoy Gateway](https://theagentrouter.ai/docs/getting-started/prerequisites) and [Agent Router](https://theagentrouter.ai/docs/getting-started/installation).
2. Create the namespace `production`, which the MCP server may edit.
3. Apply `agent-router.yaml`, which creates the namespace `tools`.
4. Create the ConfigMap `superbox-ca` in `tools`, as in [Getting Started](../README.md#run-it-in-a-cluster). If superboxd's certificate is public, replace `caCertificateRefs` with `wellKnownCACertificates: System`.
5. Point your MCP client at `http://agent-router.envoy-gateway-system.svc:3000/mcp`.

The rules are the same as for [agentgateway](#agentgateway). A box with a network policy needs a rule that lets it reach port 3000 in `envoy-gateway-system`.

## OpenBao

1. Set `BAO_ADDR` and `BAO_TOKEN`.
2. Run the script with the issuer and, for a private CA, its certificate:

   ```sh
   sh examples/openbao.sh https://superbox.example.com ca.crt
   ```

A proved box can then log in with the role `deploy` and read `secret/deploy-key`.

HashiCorp Vault has the same JWT auth method, with `VAULT_ADDR`, `VAULT_TOKEN` and the `vault` command.

## OpenShell

Token requests need OpenShell's [SPIFFE setup](https://docs.nvidia.com/openshell/latest/how-it-works/providers/profiles), with SPIRE in the cluster.

1. Install superbox with `openshell` in `namespaces`, `spiffe.enabled=true` and `spiffe.trustDomain` set to the trust domain of that SPIRE. Unless superboxd's certificate is public, also set `service.http=true`. If it is, put its name into `token_endpoint` in `openshell-profile.yaml`, with `https://`.
2. Apply `openshell-policy.yaml`. It selects the pods that agents run in. The supervisor pod next to each one asks for tokens on the agent's behalf and is not a box itself.
3. Import the profile, create a provider from it, and start a sandbox with that:

   ```sh
   openshell profile import -f examples/openshell-profile.yaml
   openshell provider create --name superbox-mcp --type superbox-mcp --runtime-credentials
   openshell sandbox create --name demo --provider superbox-mcp
   ```

Sandboxes from OpenShell's experimental [warm capacity](https://docs.nvidia.com/openshell/latest/how-it-works/gateways/configuration#experimental-warm-capacity) get no token. Their pods keep the label they had before a sandbox was assigned to them, so superboxd cannot match the two.

## Other Products

A product can use the same rules if it checks the claims of a JWT and accepts the algorithm ES384. Not all do: the JWT checks of [AWS Application Load Balancers](https://docs.aws.amazon.com/elasticloadbalancing/latest/application/listener-verify-jwt.html) and [Amazon API Gateway](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-jwt-authorizer.html) only take RSA signatures. Both can still pass requests on to something that decides.
