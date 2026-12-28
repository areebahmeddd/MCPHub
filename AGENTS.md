# Agent Guide

Rules for changing this repository. They bind people and AI agents alike. Read [docs/spec/ARCHITECTURE.md](docs/spec/ARCHITECTURE.md) first.

## What Must Stay True

- **Only `proved` opens doors.** Missing, stale, ambiguous or contradictory findings are never `proved`. When in doubt, `unproved`.
- **A failed attempt is only a wall if the control got through.** An outage, a slow server or a starved probe proves nothing.
- **A box that could fake the result proves nothing.** Whatever lets it change or forge its own network makes the network wall `unproved`.
- **Tokens come from signed evidence.** Nothing that a user can edit, such as the readable fields of a BoxReport, may influence a token.
- **The box learns nothing useful from a refusal.** The reason goes to the log, not to the caller.
- **Secrets are never printed or stored.** Reports name a credential and never show its value. Tokens are never logged.
- **Text from the cluster is untrusted.** It goes through `internal/render` before it reaches a terminal.

## Scope

superbox tests sandboxes and says what it found. It does not build sandboxes, route traffic, evaluate policies or offer a dashboard. Resources decide with rules they already support, so they need no superbox code. Prefer an example for an existing product over a new integration in Go.

## Code

- `internal/box` and `internal/probe` know nothing about Kubernetes or Docker. Judgment lives in `box`, I/O elsewhere.
- Add an interface when there are two real implementations, not before.
- Standard library first. A new dependency needs a reason in the pull request.
- Cryptography comes from the standard library or the libraries already in use. No formats of our own.
- Comments are rare and say why: an invariant, a magic number, a quirk of a platform. No file headers, and nothing that repeats the code. The fields in `api/` keep theirs, because `kubectl explain` shows them.
- A file is named after what it holds, and its tests sit next to it.
- Every flag, chart value and field is used, and documented where it is defined.
- YAML is in block style with short lists inline, and every workflow job and step has a `name`.

## Docs

- The project is called superbox, in lowercase, also at the start of a sentence.
- Plain American English, one idea per sentence, no em dashes. Say a thing once and link to it.
- Digits for measurements (5 minutes, 6 GB), words for small counts (four walls).
- No status lines, plans or counts that go stale.
- The landing page has a few rules of its own in [landing/README.md](landing/README.md).

## Checks

`make lint test` must pass, and `make e2e` for anything that touches the controller, the probe, the token service or the chart. A bug fix comes with a test that fails without it. After changing `api/`, run `make generate`. [CONTRIBUTING.md](CONTRIBUTING.md) covers commits and pull requests.
