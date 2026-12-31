# Contributing

## CI lanes

Every pull request runs `.github/workflows/ci.yml`, a thin caller over the
org reusable (`eshu-hq/.github` `go-collector-ci.yml` v3, pinned by peeled
commit SHA). A `changes` job selects lanes by path; `ci-complete` is the only
required check and passes when every needed lane succeeds and the rest were
legitimately skipped.

| PR changes | Lanes that run |
|---|---|
| Go sources, `go.mod`, `go.sum` | `lint`, `test`, `conformance`, `race` (+ coverage), `image`, `gosec`, `docs-check`, `public-hygiene` |
| `go.mod` / `go.sum` / `.golangci.yml` | above plus `govulncheck` |
| `testdata/**`, `**/testdata/**`, `**/*.json` fixtures | `test`, `conformance`, `docs-check`, `public-hygiene` (plus `image` for `testdata/**`) |
| `**/*.sh` | `shell`, `docs-check`, `public-hygiene` |
| `.github/workflows/**` | `actionlint` plus the Go, shell, conformance, docs-check, and public-hygiene lanes |
| Docs only (`*.md`, `LICENSE`, `CODEOWNERS`) | `docs-check`, `public-hygiene` |

The `image` lane builds the `Dockerfile` collector image on PRs that change
what it embeds; it replaced the vacuous-image `boundary` proof, which is
now off. `actionlint` runs only on workflow changes.

Pushes to `main` run every lane. A weekly schedule runs the `govulncheck` and
`gosec` sweeps; findings open or update an issue.

## Local checks

`make ci` runs the `lint`, `test`, and `race` lane commands. Run the offline
producer fixture conformance lane locally with
`go test ./... -run TestProducerFixtureConformance -count=1`. The lint lane is
`go vet`, `golangci-lint run` with the committed `.golangci.yml` (org set:
govet, staticcheck, ineffassign, unused, errcheck; gofumpt formatting),
`go mod tidy` drift, and the 500-line cap on `.go` files (plain `wc -l`, no
allowlist). Coverage must stay at or above `COVERAGE_FLOOR=90` percent of
statements; the floor only rises.
