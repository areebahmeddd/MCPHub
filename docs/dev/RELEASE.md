# Releasing

A release is a tag. The [release workflow](../../.github/workflows/release.yaml) runs all of CI first, and stops if a job fails or the changelog has no entry for the version. It publishes the GitHub release last, because its files and tag cannot be changed afterwards.

## Steps

1. Repeat the [tests done by hand](TESTING.md#by-hand) that cover what has changed.
2. In `CHANGELOG.md`, move the entries under `## [Unreleased]` to `## [X.Y.Z] - YYYY-MM-DD` and update the links at the bottom.
3. Set the new version in each of these:
   - **Chart:** `version` and `appVersion` in `charts/superbox/Chart.yaml`
   - **Install commands:** `README.md`, `SECURITY.md` and `examples/README.md`
   - **Landing page:** run `npm version X.Y.Z --no-git-tag-version` in `landing/`
4. Merge that, then tag the commit and push the tag:

   ```sh
   git tag -s vX.Y.Z -m vX.Y.Z
   git push origin vX.Y.Z
   ```

If a job fails, use **Re-run failed jobs**. Running all of them again would build the images anew under the same tag.

## What Gets Published

| What                                            | Where                                                                      |
| ----------------------------------------------- | -------------------------------------------------------------------------- |
| Both images, for amd64 and arm64                | `ghcr.io/areebahmeddd/superboxd` and `ghcr.io/areebahmeddd/superbox-probe` |
| The Helm chart                                  | `oci://ghcr.io/areebahmeddd/charts/superbox`                               |
| The command-line tool, with checksums and SBOMs | The GitHub release                                                         |

The images include an SBOM. The images, the chart and the archives get a build provenance attestation, which [SECURITY](../../SECURITY.md#verifying-a-release) shows how to check.

## One-Time Settings

Before the first release, turn on private vulnerability reporting under **Settings > Advanced Security**, and **Enable release immutability** under **Settings > General**. [SECURITY](../../SECURITY.md) relies on both.
