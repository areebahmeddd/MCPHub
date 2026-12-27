# Contributing to superbox

This guide takes you from an idea to a merged pull request. By taking part, you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.md). Report vulnerabilities privately, as [SECURITY.md](SECURITY.md) describes, never in a public issue.

## 1. Read First

1. [README.md](README.md): what superbox does
2. [docs/spec/ARCHITECTURE.md](docs/spec/ARCHITECTURE.md): how the parts work together
3. [AGENTS.md](AGENTS.md): the rules for the code, for people and AI agents alike

## 2. Set Up

You need Go 1.27+, Docker, Helm and make. The end-to-end tests also need kind, kubectl and openssl. This works on Linux, macOS and Windows. On Windows, run the commands in Git Bash.

```sh
git clone https://github.com/areebahmeddd/superbox.git
cd superbox
make build images   # the command-line tool in bin/, and both container images, tagged "dev"
make lint test
```

## 3. Make the Change

For anything larger than a fix, open an issue first, so that nobody works on something out of scope. Keep the change to one concern, and follow the conventions of the file you are in.

## 4. Test It

A bug fix comes with a test that fails without it. Run `make e2e` for a change to the controller, the probe, the token service or the chart. It takes about 6 minutes and needs 6 GB of memory for Docker. [docs/dev/TESTING.md](docs/dev/TESTING.md) says what is tested where.

## 5. Commit It

Commits follow [Conventional Commits](https://conventionalcommits.org), such as `fix(token): ...`, with one logical change each. Sign off each commit with `git commit -s` to certify the [Developer Certificate of Origin](https://developercertificate.org).

## 6. Open a Pull Request

Check these first:

- [ ] `make lint test` passes
- [ ] A bug fix has a test that fails without it
- [ ] `make generate` was run after a change to `api/`
- [ ] `CHANGELOG.md` has an entry under `## [Unreleased]` for anything a user would notice

## Releases

Releases are made by the maintainer, following [docs/dev/RELEASE.md](docs/dev/RELEASE.md).
