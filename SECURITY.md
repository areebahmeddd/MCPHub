# Security Policy

## Reporting a Vulnerability

> [!IMPORTANT]
> Do not open a public GitHub issue for security vulnerabilities.

Report privately through [GitHub](https://github.com/areebahmeddd/superbox/security/advisories/new) (the repository's **Security** tab, **Report a vulnerability**) or email [hi@areeb.dev](mailto:hi@areeb.dev).

Please include:

- What happens, and what should happen instead
- Steps to reproduce it, or a failing test
- `superbox --version` or the chart version, the Kubernetes version and the network plugin
- What an attacker gains

## Response Timeline

| Stage               | Target                                            |
| ------------------- | ------------------------------------------------- |
| Acknowledgment      | 48 hours                                          |
| Triage and severity | 5 business days                                   |
| Critical fix        | 7 days                                            |
| High fix            | 14 days                                           |
| Public disclosure   | Coordinated with the reporter after the fix ships |

We credit you in the advisory unless you prefer to stay anonymous.

## Supported Versions

Only the latest release gets fixes.

## In Scope

- A box that superbox calls `proved` although it can get out, by a way the [limits](docs/spec/THREAT-MODEL.md#limits) do not name
- A token that says more than the evidence does, or one issued to the wrong caller
- Evidence that verifies although somebody changed it
- A credential's value, or a token, in a report or a log
- Text from a cluster or a container that steers the terminal it is printed to

## Out of Scope

- Anything listed under [limits](docs/spec/THREAT-MODEL.md#limits)
- Attacks by a cluster admin, the node, or whoever can read the Secret `superboxd-keys`: they are [trusted](docs/spec/THREAT-MODEL.md#who-is-trusted)
- Vulnerabilities in the products superbox is used with: report those to them

## Verifying a Release

Releases are immutable: once one is published, its files and its tag cannot be changed. To check that a download is a file of that release, and that this repository built it:

```sh
gh release verify-asset v1.0.0 superbox_1.0.0_linux_amd64.tar.gz --repo areebahmeddd/superbox
gh attestation verify superbox_1.0.0_linux_amd64.tar.gz --repo areebahmeddd/superbox
```

The release also has `checksums.txt` and, for every archive, a software bill of materials (SBOM) in SPDX format, named after the archive with `.sbom.json` at the end.

The images and the chart are not part of the GitHub release. They carry the same proof of where they were built:

```sh
gh attestation verify oci://ghcr.io/areebahmeddd/superboxd:1.0.0 --repo areebahmeddd/superbox
gh attestation verify oci://ghcr.io/areebahmeddd/superbox-probe:1.0.0 --repo areebahmeddd/superbox

helm pull oci://ghcr.io/areebahmeddd/charts/superbox --version 1.0.0
gh attestation verify superbox-1.0.0.tgz --repo areebahmeddd/superbox
```

Each image includes its SBOM:

```sh
docker buildx imagetools inspect ghcr.io/areebahmeddd/superboxd:1.0.0 --format '{{ json .SBOM }}'
```
