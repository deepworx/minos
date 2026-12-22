# minos

## Build and test

`mise install` provides the pinned Go version.

```sh
go build ./cmd/minos
go vet ./...
go test ./...
```

## Public repo: keep it neutral

Everything here is public: the tree, commits, PRs and branch names. Describe a
change by what it does in minos, so that a reader who only knows minos follows it.

- **Infrastructure:** use neutral names in code, comments, fixtures, docs, commits
  and PRs: cluster `prod`, nodes `cp-1` and `worker-1`, label `example.com/zone`,
  addresses from `192.0.2.0/24`, made-up UUIDs. Real clusters, nodes, workloads,
  customers, domains, internal repos and incidents stay out. When a fixture comes
  from a real error, rename the identifiers and keep the error's exact shape.
- **Issue IDs:** a bare ID may appear in commit messages, PR titles and bodies, and
  branch names. The tree carries none, except `CHANGELOG.md`: release-please
  copies the PR titles into it. State the reason in your own words instead of
  quoting the issue.
- **Branches:** `<id>-<neutral slug>`, with a slug you write yourself. A branch name
  copied from the issue carries its title.

Before you commit or open a PR, check the diff, message and branch name against
each rule. No CI job does it for you.
