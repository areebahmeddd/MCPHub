#!/bin/sh
set -eu
issuer=${1:?usage: openbao.sh ISSUER [CA_FILE]}

bao auth enable -path=superbox jwt
bao write auth/superbox/config oidc_discovery_url="$issuer" bound_issuer="$issuer" \
  ${2:+oidc_discovery_ca_pem=@"$2"}

bao policy write deploy-key - <<'POLICY'
path "secret/data/deploy-key" { capabilities = ["read"] }
POLICY

bao write auth/superbox/role/deploy - <<'ROLE'
{
  "role_type": "jwt",
  "bound_audiences": ["production"],
  "user_claim": "/kubernetes/pod_uid",
  "user_claim_json_pointer": true,
  "bound_claims": {"/box/network": "proved", "/box/keys": "proved"},
  "token_policies": ["deploy-key"],
  "token_ttl": "5m",
  "token_max_ttl": "5m"
}
ROLE
