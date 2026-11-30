---
title: Contributing
description: Set up, test, commit and open a pull request; licensing; propose an official plugin or list one in the community index.
---

Thanks for helping build Hearth. Every commit follows two rules: **Conventional Commits** and a
**DCO sign-off**.

## Set up

| Tool | Version | Notes |
|------|---------|-------|
| [Go](https://go.dev/dl/) | 1.26+ | Builds are pure Go (`CGO_ENABLED=0`). `go test -race` needs a C compiler. |
| [Node.js](https://nodejs.org/) | 22.12+ (CI uses 24) | Only for the web UI and the docs site. `go build` works without it. |
| [Task](https://taskfile.dev/installation/) | 3.x | `go install github.com/go-task/task/v3/cmd/task@latest` |
| [golangci-lint](https://golangci-lint.run/docs/welcome/install/) | v2.15+ | Built with a Go version ≥ the one in `go.mod`. |
| Docker | any | Only for `task e2e*`. |

```bash
task build        # web UI + official plugins + binary into ./bin
task test         # go test ./... -race
task test:web     # web UI tests (node --test)
task lint         # SPDX headers + golangci-lint + eslint + tsc, zero findings
task e2e          # the headline demo end to end: a new device shows in < 10 s (Docker)
task dev          # web UI dev server with hot reload
task docs         # this docs site, with hot reload
```

A plain `go build ./cmd/hearth` works without Node: the binary then serves a placeholder page
instead of the web UI. Format Go code with `golangci-lint fmt`.

## Workflow

- One change = one branch = one pull request, small and focused. Unrelated refactors go in a
  separate PR; new ideas go in an issue first.
- Every PR has unit tests for new logic, and `task test` and `task lint` green. Anything touching
  enrollment, PKI or policy needs negative tests (expired, reused, revoked, denied).
- Any new action declares its class (`read`, `safe` or `dangerous`) in `internal/policy`.
- Fill in the PR template ([`.github/pull_request_template.md`](https://github.com/gvart/hearth/blob/main/.github/pull_request_template.md)):
  **What**, **Done when** (each criterion and how it passes), **Decisions**, **Checklist**.

## Commits

Use [Conventional Commits](https://www.conventionalcommits.org/) (`feat:`, `fix:`, `docs:`, `test:`,
`chore:`, `refactor:`, `ci:`, `build:`); release notes are generated from them. Sign off every
commit for the [Developer Certificate of Origin](https://developercertificate.org/), which Hearth
uses instead of a CLA:

```bash
git commit -s -m "fix(hub): close SSE stream on shutdown"
```

The `Signed-off-by` trailer must match the commit author; the `DCO` workflow checks every commit.
To fix a branch: `git rebase --signoff main`.

## Licensing

- Everything is [AGPL-3.0-only](https://github.com/gvart/hearth/blob/main/LICENSE) except `pkg/`
  (Apache-2.0, so plugins built on the SDK may use any license) and `docs/spec/` (CC-BY-4.0).
- Every Go file starts with an SPDX header, which `task lint` checks: `// SPDX-License-Identifier:
  Apache-2.0` in `pkg/`, `// SPDX-License-Identifier: AGPL-3.0-only` everywhere else.

## Plugins

- **Your own plugin** needs nothing from this repository: see [Build a plugin](plugin-guide.md).
- **List it in the community index:** open a PR adding one file,
  `plugins-index/plugins/<name>.yaml` (repo, `repo_id`, tag, the module's SHA-256, maintainer). You
  must own or maintain the repo. CI checks the release; check locally with
  `go run ./plugins-index/tool check --online plugins-index`. See
  [Community index](plugins.md#community-index).
- **Propose an official plugin:** open an issue first, with what it integrates, its commands and
  their classes, and the hosts it reaches. Official plugins live in `plugins/<name>/`, import only
  `pkg/sdk` and the standard library, are AGPL-3.0-only, ship a `README.md` (shown on their page),
  and are bundled into the hub, so they count against the 15 MB bundle gate (`task plugins:size`).
  Add the name to `officialNames` in `internal/plugins/tiers.go`.
