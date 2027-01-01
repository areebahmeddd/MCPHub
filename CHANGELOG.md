# Changelog

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0), and versions follow [Semantic Versioning](https://semver.org). The version covers the command line, the chart's values and the token's claims. The Kubernetes resources carry a version of their own, `v1alpha1`, and may change in a minor release.

## [Unreleased]

### Added

- An [example](https://github.com/areebahmeddd/superbox/blob/main/examples/README.md#agent-router) for MCP servers behind Agent Router.

### Fixed

- A pod whose box policy is gone loses its `Contained` condition even if Kubernetes refuses to delete its report.
- A box that turns out to be open loses its earlier proof, and `onBreach: Delete` applies, even if Kubernetes refuses to store the new report.

## [1.0.0] - 2026-12-28

### Added

- **[X-ray](https://github.com/areebahmeddd/superbox/blob/main/docs/guide/REFERENCE.md#xray):** `superbox xray` tests a running Docker or Podman container or a Kubernetes pod from inside, and says whether its network, kernel, files and keys walls hold. Prints text, JSON or SVG, and works as a CI check.
- **[Continuous testing](https://github.com/areebahmeddd/superbox/blob/main/docs/spec/ARCHITECTURE.md#a-round):** `superboxd` tests every pod a BoxPolicy selects when it starts, after every change and at an interval, and signs what it finds with ECDSA P-384 and ML-DSA-87.
- **[Tokens](https://github.com/areebahmeddd/superbox/blob/main/docs/spec/ARCHITECTURE.md#a-token-request):** a box exchanges its service account token or SPIFFE JWT-SVID for a JWT that says which walls are proved.
- **[Audit and Enforce modes](https://github.com/areebahmeddd/superbox/blob/main/docs/guide/ROLLOUT.md):** see what would be refused before anything is, and delete a pod whose required wall is open.
- **[Examples](https://github.com/areebahmeddd/superbox/blob/main/examples/README.md)** for the Kubernetes API, MCP servers behind agentgateway, OpenBao and OpenShell.

[Unreleased]: https://github.com/areebahmeddd/superbox/compare/v1.0.0...HEAD
[1.0.0]: https://github.com/areebahmeddd/superbox/releases/tag/v1.0.0
