# Releasing

This repository releases five Go modules. This runbook gives the rules for their `go.mod` files, the release steps with exact commands, the verification, the rollback, and the upgrade notes for consumers. The design is in [docs/design/beta-readiness.md](docs/design/beta-readiness.md), section D.

## Modules and tags

| Module | Directory | Tag | First beta |
|---|---|---|---|
| `github.com/nanostack-dev/nanostack-framework/pkg/functional` | `pkg/functional` | `pkg/functional/vX.Y.Z` | `pkg/functional/v0.23.0-beta.1` |
| `github.com/nanostack-dev/nanostack-framework/db` | `db` | `db/vX.Y.Z` | `db/v0.23.0-beta.1` |
| `github.com/nanostack-dev/nanostack-framework` | `.` | `vX.Y.Z` | `v0.23.0-beta.1` |
| `github.com/nanostack-dev/nanostack-framework/gen` | `gen` | `gen/vX.Y.Z` | `gen/v0.23.0-beta.2` |
| `github.com/nanostack-dev/nanostack-framework/s3` | `s3` | `s3/vX.Y.Z` | `s3/v0.23.0-beta.1` |

- Each module has its own version ([ADR 0014](docs/adr/0014-one-repository-with-nested-modules.md)). The root `go.mod` records the nested versions that it was tested with. Do not tag a module that did not change.
- `db` requires `pkg/functional`. The root requires `db` and `pkg/functional`. `gen` requires the root and `db` (its db step links the DB generator), and through them `pkg/functional`. So the tag order is always leaves first: `pkg/functional`, then `db`, then the root, then `gen`.
- `s3` requires the root, and through it `db` and `pkg/functional`. It is tagged after the root, before or after `gen`. The root never requires `s3`, so the AWS SDK stays out of the module graph of a service without object storage.
- `gen` holds the generators and the `nanostack` CLI (`gen/cmd/nanostack`). The root never requires `gen`, so `golang.org/x/tools` and the other generator dependencies stay out of the module graph of a runtime consumer. A service pins `nanostack` with a `tool` directive ([Consumers of nano](#consumers-of-nanostack)).
- `db/tests` and `db/examples` are never tagged. They keep their local `replace` lines.
- The module paths have no `/vN` suffix, so the major version stays 0 or 1.
- A pre-release suffix (`-beta.N`) keeps `go get ...@latest` and `go get -u` on the last release. Use it while the API can still change.

## go.mod rules

`main` is always in the **development form**. A release commit, which only a tag points to, is in the **release form**.

1. Development form (`main` and every branch): a released module requires each other module of this repository at the placeholder `v0.0.0`, with a `replace` to its relative directory (`./db`, `../pkg/functional`, `../`). The two always go together. A dependency's `replace` does not apply in the module that requires it, so `gen` also repeats the root's two `replace` lines: the root requires `db` and `pkg/functional` at `v0.0.0`. So `GOWORK=off` builds and CI test the modules of one commit together, and one pull request can change `db` and the root at once.
2. Release form (a tagged commit): no `replace`, no `v0.0.0` and no pseudo-version. A released module requires each other module of this repository at its tag. Consumers ignore `replace`, and `go install module@version` (for example of `gen/cmd/nanostack`) refuses a `go.mod` that has one.
3. A release commit is never merged into `main`. It lives on a `release/vX.Y.Z` branch, and `main` keeps the development form.
4. `go.work` and `go.work.sum` are for development only. They are git-ignored. CI sets `GOWORK=off` and uses the `replace` lines.
5. `lint/cmd/lintconfig` stays in the root module at its path, because consumers pin it as a `tool`.

`go mod tidy` works in the development form: run it with `GOWORK=off` in the module that changed.

### The release check

`.github/workflows/release.yml` runs on every pull request, on each pushed release tag, and on `workflow_dispatch` with a tag:

| Trigger | What it checks |
|---|---|
| Pull request | The development form: an intra-repository `v0.0.0` requirement has a `replace` to a relative directory and the reverse (error). Any other `replace` is an error. No `go.work` is committed (error). |
| `workflow_dispatch`, tag does not exist | A dry run before you tag: the release rules for the module of that tag, on the branch you select. |
| Pushed tag, or `workflow_dispatch` with an existing tag | The release form at the tagged commit: no `replace`, no `v0.0.0`, no pseudo-version, and each required intra-repository version is a tag in the history of this tag (leaves first). Then a scratch module runs `go get` of the tag, with this repository read from git (`GONOPROXY`) and not from the proxy cache, and `go build` and `go vet` of packages from each module. |

## Release steps

A release is a chain of at most three commits on a `release/vX.Y.Z` branch, cut from `origin/main`. The tags go leaves first: `pkg/functional`, then `db`, then the root, then `gen` and `s3`. Tag only the modules that changed; a module that did not change keeps its last tag, and the others require that tag. The example is the first beta.

Before you start:

```sh
git fetch origin --tags
git switch -c release/v0.23.0-beta.1 origin/main
git tag -l 'v*' 'db/v*' 'pkg/functional/v*' 'gen/v*' 's3/v*' --sort=-v:refname | head
```

Make sure that the new tags do not exist. A tag is never moved or deleted (see [Rollback](#rollback)). Make sure that CI passed on the `origin/main` commit.

**Wait for a tag on the remote, not in the local cache.** `go list -m` and `go mod tidy` read the local module cache first. A cache entry for a version that no tag produced (for example from a simulated release with a local `GOPROXY`) satisfies them before the tag exists, and `go mod tidy` then writes the hash of that local copy to `go.sum`. `GOPRIVATE` covers this repository, so the checksum database does not catch it, and CI fails later with a checksum mismatch. So:

- Check that a tag exists with `git ls-remote --exit-code --tags origin refs/tags/<tag>`.
- Run each `go list -m` and each `go mod tidy` of the release steps with an empty module cache: `GOMODCACHE="$(mktemp -d)"`.
- `GOPROXY=direct` and `GOPRIVATE` make Go fetch this repository with git over HTTPS. A git `url.<ssh>.insteadOf https://github.com/nanostack-dev` rule sends those fetches to SSH; when SSH is not available, run the Go commands with `GIT_CONFIG_GLOBAL` pointing at a config without that rule (the repository is public).

**A module that keeps its last tag.** The tag of a module that did not change can sit on an earlier release branch: `db/v0.23.0-beta.1` points at a commit of `release/v0.23.0-beta.1`, which is not in `main`. `release.yml` requires each required tag to be in the history of the new tag, so merge the root tag of that release (`v0.23.0-beta.1`, the last commit of its release branch) into the new release branch before the first release commit, with the `ours` strategy. The merge adds the history and keeps the tree of `origin/main`. Merge the tag, not the branch: a tag is never deleted:

```sh
git merge -s ours --no-edit v0.23.0-beta.1
git diff --quiet origin/main HEAD && git merge-base --is-ancestor 'db/v0.23.0-beta.1^{commit}' HEAD
```

### 1. pkg/functional

`pkg/functional` requires nothing from this repository, so its tag goes on the `origin/main` commit itself:

```sh
gh workflow run release.yml --ref main -f version=pkg/functional/v0.23.0-beta.1   # dry run
git tag -a pkg/functional/v0.23.0-beta.1 -m "pkg/functional v0.23.0-beta.1" HEAD
git push origin pkg/functional/v0.23.0-beta.1
git ls-remote --exit-code --tags origin refs/tags/pkg/functional/v0.23.0-beta.1
GOWORK=off GOPROXY=direct GOMODCACHE="$(mktemp -d)" \
  go list -m github.com/nanostack-dev/nanostack-framework/pkg/functional@v0.23.0-beta.1
```

### 2. db

One commit on the release branch puts `db/go.mod` in the release form. `go mod tidy` joins go-jet's two `require` blocks: before you commit, move `go-cmp` and `testify` back under `// used in tests`, so that the diff is only the `pkg/functional` line, the dropped `replace` and `go.sum` ([db/UPSTREAM.md](db/UPSTREAM.md), Dependency row):

```sh
(cd db &&
  go mod edit \
    -dropreplace github.com/nanostack-dev/nanostack-framework/pkg/functional \
    -require github.com/nanostack-dev/nanostack-framework/pkg/functional@v0.23.0-beta.1 &&
  GOWORK=off GOMODCACHE="$(mktemp -d)" go mod tidy &&
  GOWORK=off go build ./... && GOWORK=off go test -race -count=1 ./...)
git diff db/go.mod   # restore the two require blocks if tidy joined them
git commit -am "release: db v0.23.0-beta.1"
git push origin release/v0.23.0-beta.1
gh workflow run release.yml --ref release/v0.23.0-beta.1 -f version=db/v0.23.0-beta.1   # dry run
git tag -a db/v0.23.0-beta.1 -m "db v0.23.0-beta.1" HEAD
git push origin db/v0.23.0-beta.1
git ls-remote --exit-code --tags origin refs/tags/db/v0.23.0-beta.1
GOWORK=off GOPROXY=direct GOMODCACHE="$(mktemp -d)" \
  go list -m github.com/nanostack-dev/nanostack-framework/db@v0.23.0-beta.1
```

### 3. Root

One more commit puts the root `go.mod` in the release form. `go mod tidy` completes `go.sum`, and it can raise requirements, because the tagged modules add their own requirements to the graph. Review the `go.mod` diff before you commit:

```sh
go mod edit \
  -dropreplace github.com/nanostack-dev/nanostack-framework/db \
  -dropreplace github.com/nanostack-dev/nanostack-framework/pkg/functional \
  -require github.com/nanostack-dev/nanostack-framework/db@v0.23.0-beta.1 \
  -require github.com/nanostack-dev/nanostack-framework/pkg/functional@v0.23.0-beta.1
GOWORK=off GOMODCACHE="$(mktemp -d)" go mod tidy
git diff go.mod
GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test ./...
git commit -am "release: v0.23.0-beta.1"
git push origin release/v0.23.0-beta.1
gh workflow run release.yml --ref release/v0.23.0-beta.1 -f version=v0.23.0-beta.1   # dry run
git tag -a v0.23.0-beta.1 -m "v0.23.0-beta.1: <one-line summary>" HEAD
git push origin v0.23.0-beta.1
gh release create v0.23.0-beta.1 --prerelease --verify-tag --notes-file <notes>
```

The CHANGELOG.md entries land on `main` before the release, in the pull requests that make the changes.

At the root release commit, `go test ./...` fails in `internal/layers` (`TestNoUpwardImports`) with `go: updates to go.mod needed`. The test runs `go list` in `gen`, and `gen/go.mod` is still in the development form: it requires `db` at `v0.0.0`, and the root now requires the `db` tag. This is expected. The test passes again after the `gen` commit of step 4. Every other package must pass.

### 4. gen

One more commit puts `gen/go.mod` in the release form. It drops the three `replace` lines and requires the root tag. `go mod tidy` then requires `db` and `pkg/functional` at their tags where `gen` needs them. Review the `go.mod` diff before you commit. `gen` must require a root tag that has no `gen/` directory, the root tag of step 3. The real `v0.23.0-beta.1` root tag and older ones still hold the `gen/...` packages, and a consumer that resolves both modules fails with `ambiguous import`; the consumer build of `release.yml` fails the same way. So `gen`'s first tag is `gen/v0.23.0-beta.2`, with root `v0.23.0-beta.2`. The example keeps the version of the other steps:

```sh
(cd gen &&
  go mod edit \
    -dropreplace github.com/nanostack-dev/nanostack-framework \
    -dropreplace github.com/nanostack-dev/nanostack-framework/db \
    -dropreplace github.com/nanostack-dev/nanostack-framework/pkg/functional \
    -require github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.1 &&
  GOWORK=off GOMODCACHE="$(mktemp -d)" go mod tidy &&
  GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test ./...)
git diff gen/go.mod
git commit -am "release: gen v0.23.0-beta.1"
git push origin release/v0.23.0-beta.1
gh workflow run release.yml --ref release/v0.23.0-beta.1 -f version=gen/v0.23.0-beta.1   # dry run
git tag -a gen/v0.23.0-beta.1 -m "gen v0.23.0-beta.1" HEAD
git push origin gen/v0.23.0-beta.1
git ls-remote --exit-code --tags origin refs/tags/gen/v0.23.0-beta.1
```

`release.yml` builds a scratch consumer that pins `gen/cmd/nanostack` with `go get -tool` and runs `go tool nanostack`, as a service does.

At the `gen` release commit, `go test ./...` in `gen` fails in `gen/pipeline` and `gen/repo`. Their fixture modules (`pipeline/testdata/app`, `pipeline/testdata/dbapp`, `repo/testdata/problems/module`) replace the root with the repository directory and require `db` at `v0.0.0`, but the root and `gen` are now in the release form. The committed `nanogen.sum` of a fixture also records the development versions. This is expected, and CI on `main` runs these tests in the development form. Every other package must pass. Before you tag `gen`, check the release form with a consumer outside the repository instead:

```sh
cp -R gen/pipeline/testdata/dbapp "$scratch" && cd "$scratch" && rm go.sum
# go.mod: require the root and db tags of this release, and
# replace github.com/nanostack-dev/nanostack-framework/gen => <repository>/gen
go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nanostack@<version> && go mod tidy
go build ./... && go vet ./...
go tool nanostack gen && go tool nanostack gen -check -fresh   # needs Docker or NANO_GEN_DATABASE_URL
```

The first `nanostack gen` rewrites only `nanogen.sum` (its version lines). `-check -fresh` must then pass.

### 5. s3

One more commit puts `s3/go.mod` in the release form. It drops the three `replace` lines and requires the root tag, and `go mod tidy` then requires `db` and `pkg/functional` at their tags. When only `s3` changed, this is the only commit: cut the branch from `origin/main` and merge the last root tag into it first (see "A module that keeps its last tag" above):

```sh
(cd s3 &&
  go mod edit \
    -dropreplace github.com/nanostack-dev/nanostack-framework \
    -dropreplace github.com/nanostack-dev/nanostack-framework/db \
    -dropreplace github.com/nanostack-dev/nanostack-framework/pkg/functional \
    -require github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.11 &&
  GOWORK=off GOMODCACHE="$(mktemp -d)" go mod tidy &&
  GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test -tags integration ./...)
git diff s3/go.mod
git commit -am "release: s3 v0.23.0-beta.1"
git push origin release/s3-v0.23.0-beta.1
gh workflow run release.yml --ref release/s3-v0.23.0-beta.1 -f version=s3/v0.23.0-beta.1   # dry run
git tag -a s3/v0.23.0-beta.1 -m "s3 v0.23.0-beta.1" HEAD
git push origin s3/v0.23.0-beta.1
git ls-remote --exit-code --tags origin refs/tags/s3/v0.23.0-beta.1
```

The root tag must hold every root package that `s3` uses. When `s3` needs a change of the root that no tag has, release the root first.

### 6. Verify

- The push of each tag starts `release.yml`. Make sure that the run for each tag passed: `gh run list --workflow release.yml --limit 5`. To run the verification again: `gh workflow run release.yml --ref main -f version=v0.23.0-beta.1`. Each tag has its own concurrency group, so you can dispatch more than one tag at a time.
- Do the consumer build check of [docs/runbooks/deployment.md](docs/runbooks/deployment.md) in echopoint and anchor with the published tag, in a scratch copy or a branch. Before the tags exist, that check must replace every released module that the service resolves (step 1 of that runbook): a replace of the root module alone leaves `db` and `pkg/functional` at versions that are not tagged, and a service that pins `nanostack` also resolves `gen`.

## Consumers of nanostack

A service runs the generators through a `tool` directive in its own `go.mod`. The directive pins the `gen` module, and `go.sum` records it:

```sh
go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nanostack@<gen tag>
go tool nanostack gen
```

`go tool nanostack gen` runs every step in order, and CI runs it with `-check` ([generation](docs/generation.md#the-pipeline-nanostack-gen)). The pipeline rejects a `//go:generate` line that runs `nanostack gen`. The tool's dependencies (`golang.org/x/tools` among them) join the service's module graph, not the graph of a module that only imports the framework's runtime packages. The framework's own root module cannot pin `nanostack` this way: `gen` requires the root, so a `tool` line in the root `go.mod` would bring `gen` and its dependencies back into the root graph. It runs `go -C <path to gen> run ./cmd/nanostack gen -dir <directory>` instead.

## Rollback

- Never move or delete a pushed tag. The Go module proxy and the checksum database keep the first content of a version. A moved tag gives a checksum error to every consumer that already has the old content.
- To replace a bad version, publish the next pre-release or patch (for example `db/v0.23.0-beta.2`). Then require it in the release commits of the modules that depend on it, and tag those again, leaves first.
- Add a `retract` directive for the bad version to the `go.mod` of the module in the next release, with a comment that gives the reason:

  ```
  retract v0.23.0-beta.1 // go.sum hash mismatch in db; use v0.23.0-beta.2
  ```

- A consumer goes back to the last good version with `go get <module>@<version>`, then `go mod tidy`.

## Upgrade from v0.23.0-beta.11

Root `v0.23.0-beta.12` logs a request the client left at info, and fails the start on a malformed `migrations` or `pglock` section ([CHANGELOG.md](CHANGELOG.md#v0230-beta12)). The other modules keep their tags.

1. Bump: `go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.12 && go mod tidy`.
2. Tests that pin the warn level of "Request abandoned by client", or of an error line under a cancelled request context, now read info.
3. A log handler that detaches the context must run after any rule that calls `log.ClientLeft`.
4. Alerts and saved searches that look for cancelled requests must not filter on warn.

## Upgrade from v0.23.0-beta.10

Root `v0.23.0-beta.11` and `pkg/functional/v0.23.0-beta.2` remove packages and types that no service imports, and root and `gen/v0.23.0-beta.12` fix bugs ([CHANGELOG.md](CHANGELOG.md#v0230-beta11-genv0230-beta12-and-pkgfunctionalv0230-beta2)). `db` keeps `db/v0.23.0-beta.6`.

1. Bump: `go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.11 && go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nanostack@v0.23.0-beta.12 && go mod tidy`, then `go tool lintconfig` where the service generates its lint config.
2. Replace the import `redis/nanocache` with `redis/nanoredis/cache` and `nanocache.` with `cache.`, then run `go tool nanostack gen`, which rewrites `wire.gen.go`. `grep -rln 'redis/nanocache' --include='*.go' .` finds the files.
3. `pkg/retry`, `pkg/testkit/ct`, `pkg/testkit/openapi`, `functional.Either` and `functional.Lazy` have no replacement in the framework. A module that still uses one keeps its own copy.
4. A permission name with a space around the resource or the action now fails `permission_name` and `IsPermissionName`. Check stored names before you upgrade if the service validates them again.

## Upgrade from v0.23.0-beta.9

Root `v0.23.0-beta.10` makes `pg/nanomigrate` rerun a migration that Postgres aborted as a deadlock victim ([CHANGELOG.md](CHANGELOG.md#v0230-beta10)). `db`, `pkg/functional` and `gen` keep `db/v0.23.0-beta.6`, `pkg/functional/v0.23.0-beta.1` and `gen/v0.23.0-beta.11`.

1. Bump the root: `go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.10 && go mod tidy`, then `go tool lintconfig` where the service generates its lint config.
2. Nothing else is required. A database that an older release left with an invalid index needs the manual repair in [troubleshooting](docs/development/troubleshooting.md#a-migration-fails-with-deadlock-detected).

## Upgrade from v0.23.0-beta.8

Root `v0.23.0-beta.9` adds `redis/nanoredis` (`cache`, `throttle`, `semaphore`) and moves `redis/nanocache` to `redis/nanoredis/cache` ([CHANGELOG.md](CHANGELOG.md#v0230-beta9)). `db`, `pkg/functional` and `gen` keep `db/v0.23.0-beta.6`, `pkg/functional/v0.23.0-beta.1` and `gen/v0.23.0-beta.11`.

1. Bump the root: `go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.9 && go mod tidy`, then `go tool lintconfig` where the service generates its lint config.
2. Nothing else is required: `redis/nanocache` forwards every name to `redis/nanoredis/cache` for this release.
3. To move now: replace the import `redis/nanocache` with `redis/nanoredis/cache` and `nanocache.` with `cache.` (`grep -rln 'redis/nanocache' --include='*.go' .`), then run `go tool nanostack gen`, which rewrites `wire.gen.go`. Check `errors.Is` on `ErrInvalidPrefix` rather than its text, which now starts with `cache:`.

## Upgrade from v0.23.0-beta.7

Root `v0.23.0-beta.8`, `db/v0.23.0-beta.6` and `gen/v0.23.0-beta.11` tighten the scope rule of derived methods ([CHANGELOG.md](CHANGELOG.md#genv0230-beta11-v0230-beta8-and-dbv0230-beta6)). `pkg/functional` keeps `v0.23.0-beta.1`.

1. Bump: `go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.8 github.com/nanostack-dev/nanostack-framework/db@v0.23.0-beta.6 && go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nanostack@gen/v0.23.0-beta.11 && go mod tidy`, then `go tool lintconfig` where the service generates its lint config.
2. Run `go tool nanostack gen`. A derived name now gives every `Postgres.Scopes` column of its table, scope words first; follow each refusal's rename. `Postgres.ScopeImplies` lets one scope word stand for another only on a table whose validated foreign key proves it (NOT NULL columns or MATCH FULL).
3. For each `Postgres.ContextScopes` entry, set `Present` (derived deletes and writes fail closed with `nanorepo.ErrNoContextScope` when the context carries no value), or set `AllowFailOpenWrites` after a review of why a delete or update without the context must reach every value. Without one of them, a derived delete or update on that table is refused.
4. Review `go tool nanostack gen repo -inventory` (every `UNSCOPED`, `CROSS-`, `ORG-WIDE`, `FAIL-OPEN (reviewed)` and `HAND-WRITTEN (derivable)` method) in the upgrade pull request. `nanostack gen` and `-check` verify the scope coverage of the derived code on every run.

## Upgrade from v0.23.0-beta.6

`db/v0.23.0-beta.5`, root `v0.23.0-beta.7` and `gen/v0.23.0-beta.10` derive repository writes ([CHANGELOG.md](CHANGELOG.md#genv0230-beta10-v0230-beta7-and-dbv0230-beta5)). `pkg/functional` keeps `v0.23.0-beta.1`.

1. Bump all three: `go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.7 github.com/nanostack-dev/nanostack-framework/db@v0.23.0-beta.5 && go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nanostack@gen/v0.23.0-beta.10 && go mod tidy`.
2. Nothing else is required: hand-written writes keep winning.
3. To derive writes: set `Postgres.DatabaseColumns` (such as `created_at`, `updated_at`) and the `Stamp` of each `ContextScope` in `nanogen/project.go`; add `nanorepo.ToRow(xToRow)` (and `nanorepo.OnUnique` where a duplicate maps to a domain error) to each `nanorepo.Implement`; rename each write into the grammar, passing the scope from the principal at the call sites; delete the bodies; run `go tool nanostack gen`.

## Upgrade from v0.23.0-beta.5

Root `v0.23.0-beta.6` and `gen/v0.23.0-beta.9` add short scope names and context scopes to derived methods ([CHANGELOG.md](CHANGELOG.md#genv0230-beta9-and-v0230-beta6)). `db` and `pkg/functional` keep `v0.23.0-beta.4` and `v0.23.0-beta.1`.

1. Bump both: `go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.6 && go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nanostack@gen/v0.23.0-beta.9 && go mod tidy`.
2. Optional: name the tenant columns in `nanogen/project.go`, such as `ScopeNames: map[string]string{"organization_id": "Org", "workspace_id": "Workspace"}`.
3. A service with `Postgres.ContextScopes`: run `go tool nanostack gen`. Each derived read or delete on a table with a context scope column that does not name it is refused. Rename a read that must filter the context to the short form (`FindByOrgAndWorkspaceAndID`); rename a read that must stay across the context to end in `Internal` (`CountByOrgInternal`), which keeps its behaviour; hand-write such a delete.

## Upgrade from v0.23.0-beta.4

Root `v0.23.0-beta.5` removes `pkg/search` and `transactor.Keys` ([CHANGELOG.md](CHANGELOG.md#v0230-beta5)). `db`, `pkg/functional` and `gen` keep `v0.23.0-beta.4`, `v0.23.0-beta.1` and `v0.23.0-beta.8`.

1. Bump the root: `go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.5 && go mod tidy`.
2. Replace each import of `github.com/nanostack-dev/nanostack-framework/pkg/search` with `github.com/nanostack-dev/nanostack-framework/db/search`. `grep -rln 'nanostack-framework/pkg/search' --include='*.go' .` finds them. Nothing else changes: the names, errors and cursors are the same.
3. Replace each `transactor.Keys(sorts, columns, tiebreak)` with `transactor.StrictKeys` and handle its error. A sort field with no key is now `search.ErrUnknownSort` instead of being dropped, so validate `sort_by` against the keys first, or map the error to the 400 your API answers for an unknown sort.

## Upgrade to the nanostack CLI

`gen/v0.23.0-beta.7` renames the CLI from `nano` to `nanostack` ([CHANGELOG.md](CHANGELOG.md#genv0230-beta7)). It is retracted: its repo step reads the files a service already has as hand-written, so upgrade to `gen/v0.23.0-beta.8`. The root, `db` and `pkg/functional` stay at `v0.23.0-beta.4`, `v0.23.0-beta.4` and `v0.23.0-beta.1`.

1. Swap the tool directive, then regenerate:

   ```sh
   go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nano@none
   go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nanostack@v0.23.0-beta.8
   go mod tidy
   go tool nanostack gen
   ```

   The run rewrites the header of every generated file from "Code generated by nano gen" to "Code generated by nanostack gen". It changes nothing else, so commit the regenerated files in the same pull request. The db step's outputs change with their headers, so `nanogen.sum` misses once: run it with Docker or `NANO_GEN_DATABASE_URL`, as `-fresh` does.
2. Replace `go tool nano gen` with `go tool nanostack gen` in scripts, Makefiles, CI workflows and agent instructions. `grep -rn 'tool nano gen\|cmd/nano\b' .` finds them.

## Upgrade from v0.23.0-beta.3

[CHANGELOG.md](CHANGELOG.md), `gen/v0.23.0-beta.6`, `db/v0.23.0-beta.4` and `v0.23.0-beta.4 (root)`, lists every change. Steps 1 and 2 are the upgrade. Step 3 adopts searches, one search in each pull request. The upgrade changes no status, error code or response field of a service API: the new search errors come only from generated searches.

1. Upgrade the three modules together. `pkg/functional` did not change and stays at `v0.23.0-beta.1`:

   ```sh
   go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.4 \
     github.com/nanostack-dev/nanostack-framework/db@v0.23.0-beta.4
   go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nano@v0.23.0-beta.6
   go mod tidy
   go build ./... && go vet ./...
   ```

   The `gen` module version is `v0.23.0-beta.6`, not `v0.23.0-beta.4`: `gen/v0.23.0-beta.4` and `gen/v0.23.0-beta.5` were fix releases of `gen` only. Code that imports `pkg/search` compiles unchanged: it now holds aliases of `db/search`. Move each import to `db/search` when you touch the file.
2. Regenerate. Run `go tool nano gen -fresh`, with Docker or `NANO_GEN_DATABASE_URL`. The db step adds `ColumnTypes()` and `ForeignKeys()` to every table type, so every table file and every `output` line of `nanogen.sum` changes. The repo step rewrites each base: `XContains` now trims the term, ignores case with `ILIKE` on PostgreSQL, matches `%`, `_` and `!` literally, and matches every row for a blank term; an `inet`, `jsonb` or `uuid` column no longer gets `XContains`, `XEqualsIgnoreCase`, `X(v)` or `XIn(vs...)`. Read the base diff for each use of `XContains` and each derived method that the run now refuses. Commit the models, the bases and `nanogen.sum`.
3. Adopt searches with the checklist of [generated code](docs/generated-code.md#adopting-searches-in-a-service). Before each search pull request merges, do the gate grep of that checklist: a generated search changes `full_text_search`, range bounds, sort cursors and page limits.

## Upgrade from v0.23.0-beta.2

[CHANGELOG.md](CHANGELOG.md), `gen/v0.23.0-beta.3`, `db/v0.23.0-beta.3` and `v0.23.0-beta.3 (root)`, lists every change. Steps 1 and 2 are the upgrade. Steps 3 to 6 adopt codegen part 1 ([generation](docs/generation.md)); each one is its own pull request, in this order. `db` changed only by addition, and the root changed `pkg/search` without a change to its error text or its 400 answers, so the upgrade changes no status, error code or response field of a service API.

1. Upgrade the three modules together. `pkg/functional` did not change and stays at `v0.23.0-beta.1`:

   ```sh
   go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.3 \
     github.com/nanostack-dev/nanostack-framework/db@v0.23.0-beta.3
   go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nano@v0.23.0-beta.3
   go mod tidy
   go build ./... && go vet ./...
   ```

   The version after `@` is the module version (`v0.23.0-beta.3`), not the tag (`gen/v0.23.0-beta.3`). `gen/jet` is removed: a file that imports it no longer builds, so do step 3 in the same change. A `dbgen.go` that imports `db/generator/...` still builds, so it can stay until step 3.
2. Check the lint configuration for [golang/go#81188](https://github.com/golang/go/issues/81188). Go 1.27.0 to 1.27.3 write export data that loses the order of generic methods, so govet `nilness` and staticcheck `SA4023` misread facts in every package that imports a type with generic methods. The repository bases of step 5 declare generic methods (each `pkg/db/transactor` function that is generic). Keep both checks off until `go.mod` pins Go 1.27.4 or later:
   - A service that generates `.golangci.yml` with `go tool lintconfig` already has both entries from the base. Run `go tool lintconfig -check` after the upgrade.
   - A service with its own configuration copies the two `TEMP(golang/go#81188)` entries of [lint/base.golangci.yml](lint/base.golangci.yml): `nilness` under `govet.disable`, and `-SA4023` under `staticcheck.checks`. Use the linter release that [lint/README.md](lint/README.md#generic-methods-and-the-smoke-test) requires.
   - Delete each `.golangci.local.yml` rule that only hid a `nilness` or `SA4023` finding, and lower `exclusion-budget`.
   - When Go 1.27.4 ships, follow "To enable the checks again" in [lint/README.md](lint/README.md#generic-methods-and-the-smoke-test).
3. Move the models to `nano gen db` ([generation](docs/generation.md#database-nanostack-gen-db)):
   1. Write `nanogen/project.go` with `Postgres`, if the service has no such file yet. Paths are relative to the directory that `nano gen` runs on. Set `Env` when the `.env.example` is not next to `Config` (echopoint and anchor: `Env: ".env.example"`), or the first run deletes the declared file as an orphan:

      ```go
      var Project = project.Project{ //nolint:gochecknoglobals // a declaration nano gen reads
      	Postgres: &project.Postgres{
      		Name:  "anchor",                             // writes internal/db/gen/anchor
      		Image: "timescale/timescaledb:2.23.0-pg18", // when the migrations need an extension
      	},
      	Env: ".env.example",
      }
      ```

      `Migrations` (`migrations`), `Out` (`internal/db/gen`) and `Schema` (`public`) are the defaults.
   2. Delete each `//go:generate` line that runs `nano gen` or the OpenAPI code generator: the pipeline refuses them. When the service does not move its API to the pipeline in this change, keep its OpenAPI generation outside `go:generate` until it does.
   3. Run `go tool nano gen`. It needs Docker, or `NANO_GEN_DATABASE_URL` to a PostgreSQL server where the user has `CREATEDB`. Compare each model and table file with the file of the old generator: the files get a `Code generated by nano gen db` header and each table type gets `UniqueKeys()`. Check the columns of type `text[]`: the db step maps a one-dimensional `text[]` to a string array type, as the `useArray` hook of echopoint's `dbgen.go` did.
   4. Delete `dbgen.go` and its generation script, and commit the models, the table files and `<Out>/<Name>/nanogen.sum`. A later run that finds the same inputs in `nanogen.sum` opens no database. A framework upgrade changes a version line in `nanogen.sum`, so the first run after an upgrade needs a database again.
4. Run `go tool nano gen -check -fresh` in CI, with Docker or `NANO_GEN_DATABASE_URL`. `-fresh` ignores `nanogen.sum` and generates from the migrations, so a stale model or key fails the job. It covers what the `wire.Run` and `genconfig.Run` freshness tests checked, so they can go.
5. Declare the repositories ([generation](docs/generation.md#repositories-nanostack-gen-repo), [ADR 0026](docs/adr/0026-nano-gen-repo.md)). In each repository package, bind each interface to its implementation and table in a `func _()` in a file without a build tag:

   ```go
   func _() {
   	nanorepo.Implement[ItemRepository, itemRepositoryImpl](table.Items, itemToDomain)
   }
   ```

   The mapper takes no state: a function, or `nanorepo.NoMapper[model.Items]`. Run `go tool nano gen`: it writes `repo_base.gen.go`, and `<file>_repo.gen.go` for the methods it derives from their names. Embed the base in the implementation and set it with the generated constructor. A hand-written method wins over a derived one and keeps its body. Every other method fails the run at its line, with the signature to paste. `go tool nano gen repo -explain` shows how each method resolves. A method whose behaviour changes (a derived name that drops a filter the hand-written body had, for example a scope from the context) changes the API: review each binding against the body that it replaces.
6. Set `Postgres.Scopes` to the tenant columns (echopoint: `organization_id`). The repo step then warns on each hand-written function that reads or writes a scoped table through its base without a scope column, unless its name ends in `Internal`. A warning keeps exit 0.

When a step changes a status, an error code or a response field after all, update the gate flows that assert the old value before its pull request merges.

## Upgrade from v0.23.0-beta.1

[CHANGELOG.md](CHANGELOG.md), `gen/v0.23.0-beta.2` and `v0.23.0-beta.2 (root)`, lists every change. Steps 1 to 5 are the upgrade. Steps 1 to 3 were run on echopoint and anchor before the tags existed, with the replaces of [the deployment runbook](docs/runbooks/deployment.md): both built and vetted, and passed their generated-file tests after step 3; anchor needs the seven field renames of step 3 before `go vet` passes again. Steps 1 to 3 ran again on both services with the published tags. Step 6 moves a service to the pipeline and is its own pull request.

1. Upgrade the root module. `db` and `pkg/functional` did not change and stay at `v0.23.0-beta.1`:

   ```sh
   go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.2
   ```

2. `cmd/nano` moved to the `gen` module, at `gen/cmd/nano`, so `go run github.com/nanostack-dev/nanostack-framework/cmd/nano` fails. Pin the tool once and change each `//go:generate` line:

   ```sh
   go get -tool github.com/nanostack-dev/nanostack-framework/gen/cmd/nano@v0.23.0-beta.2
   grep -rl 'nanostack-framework/cmd/nano' --include='*.go' . \
     | xargs sed -i '' 's#go run github.com/nanostack-dev/nanostack-framework/cmd/nano#go tool nano#g'
   go mod tidy
   ```

   (On Linux, use `sed -i` without `''`.) A Go file that imports a `gen/...` package (a `genconfig.Run` or `wire.Run` test) resolves it through the `tool` requirement. `nano` links oapi-codegen v2.8.2, so the pin raises a service's `github.com/oapi-codegen/oapi-codegen/v2` requirement to v2.8.2 (echopoint and anchor were on v2.8.0). Run the service's oapi-codegen `//go:generate` lines again and review the diff.
3. Generate the wiring again (`go generate ./cmd/app`, or `go tool nano gen wire -dir . -out .` in the manifest package). The local variables of `wire.gen.go` change names. The `Overrides` and `Components` fields that shared one name now carry the last elements of their import paths, the first one without a number included: in anchor, `ServiceService` became `ResourceServiceService`, `RepositoryRepository2` became `ResourceRepositoryRepository` and `ServiceService4` became `SessionServiceService`. Rename them where tests set or read them; `go vet ./...` lists each one. A `wire.Run(wire.Options{Check: true})` test fails until the file is generated again.
4. Check the code that reads generator errors and exit codes. `wire.Error` and `wire.Diagnostic` are removed: `wire.Generate` and `wire.Run` return `*gen.Error` values joined with `errors.Join`, and the fix is on its own `fix:` line. `nano` exits 3 when the go command or the file system fails. `nano gen config` loads with `-tags=nanogen`, so each `Config` struct sits in a file without a build tag.
5. Check the alerts, dashboards and gate flows that read log lines:
   - `nano: build failed`, and the App's start, runner and stop failures, are Error lines with that message. Before, they reached the service's handler as Info lines whose message began with `ERROR`.
   - With `LOG_WIRE=legacy`, the line's time and every `time.Time` attribute are RFC 3339 in whole seconds.
   - With `LegacySummary`, the request summary message is `METHOD /path -> STATUS (duration)`, the line has a `caller`, and its level is Error only for a 5xx status.
   - A key set with `Logger.With` that the context also carries is written once. A PostgreSQL statement cancelled at the client's request logs at Warn, and `pkg/search` client errors at Debug.
6. Move to the pipeline, in its own pull request ([generation](docs/generation.md#the-pipeline-nanostack-gen)):
   1. Write `nanogen/project.go` before the first run. Set `Env` when the `.env.example` is not next to `Config`. The path is relative to the directory that `nano gen` runs on, the module root, so echopoint and anchor write `Env: ".env.example"`; the `../../.env.example` of their `//go:generate` lines is relative to `cmd/app`. Without it, the first run writes a new `.env.example` next to `Config` and deletes the declared one as an orphan.
   2. Declare the spec, the server package and each Go client in `API`. Delete the `//go:generate` lines that run `nano` or oapi-codegen, the oapi-codegen configuration files, and the client spec scripts that `PlainTypes` replaces: the pipeline refuses those lines.
   3. Tag every operation of a spec that has a server, and declare each tag under the top-level `tags` ([the tag split](docs/generation.md#the-tag-split)). Give each tag its own handler, whose constructor returns the tag interface (`func NewEmailHandler(...) api.EmailServer`), list the constructors and `api.NewHandlers` in `nano.Providers`, and pass `*api.Handlers` to `NewHTTPHandler`.
   4. Move each `nano gen validate -allow` pointer to an `x-nano-unenforced: "<reason>"` extension on the schema.
   5. Run `go tool nano gen`. The server and client files change only in their header lines, and `handlers.gen.go` is new. `wire.gen.go` moves into the manifest package; a `wire.gen.go` that `nano gen wire` wrote to another directory is deleted as an orphan.
   6. Run `go tool nano gen -check` in CI. It covers what the `wire.Run` and `genconfig.Run` freshness tests checked, so they can go.

Optional, when they help: `nanoserver.ReadinessMiddleware` reports readiness through a pinned `/health` body; `nanoapisec.ChiModule` replaces `modules/apisec` on a chi service; `errorenvelope.Options.Log` with `StrictErrorHandlerLog` keeps the `request failed` lines of `StrictErrorHandler` on the nano HTTP stack; `defaultenv` lets one variable feed two settings (anchor's `ENVIRONMENT`).

## Upgrade from v0.22.0

This is the minimum upgrade. fx modules, zerolog and the legacy HTTP stack keep working at run time. The lint standard of the new version refuses zerolog and the deprecated packages, so step 5 adds exclusions for them.

1. Upgrade the root module. `go mod tidy` adds `pkg/functional` and `db`:

   ```sh
   go get github.com/nanostack-dev/nanostack-framework@v0.23.0-beta.1
   go mod tidy
   ```

   Upgrade the root and `pkg/functional` together. A module graph that keeps root v0.22.0 (which contains `pkg/functional`) next to the `pkg/functional` module fails with "ambiguous import". The `pkg/functional` import path does not change.

   The root module requires `github.com/testcontainers/testcontainers-go` v0.45.0 (for `pkg/testkit/redistest`), so `go mod tidy` raises the service's requirement to v0.45.0. Echopoint and anchor moved from v0.43.0. Their `testcontainers-go/modules/*` requirements stayed at v0.43.0 and their suites passed. Raise the modules to v0.45.0 in the same change, so core and modules come from one release, and run the container suites (step 7).
2. Change every go-jet import to Nanostack DB. `pkg/db/transactor` and `pkg/jetx` now take Nanostack DB types, and go-jet types do not satisfy them:

   ```sh
   grep -rl 'github.com/go-jet/jet/v2' --include='*.go' . \
     | xargs sed -i '' 's#github.com/go-jet/jet/v2/#github.com/nanostack-dev/nanostack-framework/db/#g'
   go mod tidy   # drops github.com/go-jet/jet/v2
   ```

   (On Linux, use `sed -i` without `''`.) The paths `pkg/db/transactor`, `pkg/jetx`, `pkg/search` and `pkg/db/pgerr` do not change.
3. Change the model generator (`dbgen.go`) to import `github.com/nanostack-dev/nanostack-framework/db/generator/postgres` and `.../db/generator/template`. Regenerate the models and review the diff. A model changes in more than its imports only where a template renames a field: the generator then adds a `column:"<name>"` tag.
4. Review the changes that can change SQL or values (go-jet v2.15.0 to v2.16.1 + #628, and the fork):
   - `Raw` with named arguments where one name is a prefix of another (`:id`, `:id_2`) now binds the correct value.
   - A type wrapper such as `IntExp(expr)` no longer changes `expr`.
   - A `functional.Option` field in a scan destination is filled by qrm like a `*T` field. A `functional.Option` value in `MODEL`, `VALUES`, `SET`, `Literal` or `Raw` is NULL when it is absent. None in `MODEL` gives NULL, not DEFAULT. Search the models and `QRM` destinations for `functional.Option` first.
   - `FOR(locks ...RowLock)` is variadic. Call sites compile unchanged. A type that implements `SelectStatement` itself must change.
   The full list is in [docs/design/beta-readiness.md](docs/design/beta-readiness.md), section A5, and in [db/UPSTREAM.md](db/UPSTREAM.md).
5. Regenerate the lint configuration (`go tool lintconfig`; `lintconfig -check` fails until you do) and silence what the new standard refuses until the service migrates. A rule of `.golangci.local.yml` names its linters and one `path`, and `exclusion-budget` counts the linters it names (see [lint/README.md](lint/README.md#adding-the-standard-to-existing-code)). `lintconfig` refuses a rule without a `path`, so one rule on a message text cannot cover the whole service. Add one rule per importing file, with a `text` that keeps the rule to the deprecation, and raise the budget in the same reviewed change:
   - **The deprecated packages.** The legacy packages (`modules/...` except `modules/nanofx`, `app`, `pkg/fxlog`, `pkg/httputil/requestlog`, and `modules/httpserver.StrictErrorHandler`) now carry a `Deprecated:` paragraph, so staticcheck reports SA1019 at every use.
   - **zerolog.** The base configuration bans `github.com/rs/zerolog` and its subpackages with `depguard` (`lint/base.golangci.yml`, rule `deprecated`): `log/slog` is the only logging API. A service on zerolog gets a `depguard` finding at every import.

   ```yaml
   linters:
     exclusions:
       rules:
         # The fx stack and zerolog, until the service moves off them.
         - path: ^cmd/app/app\.go$
           linters: [staticcheck]
           text: 'is deprecated: removed with fx \(ADR 0013\)'
         - path: ^internal/logging/logging\.go$
           linters: [depguard]
           text: import 'github\.com/rs/zerolog
   nanostack:
     exclusion-budget: 2 # plus the rules the service already had
   ```

   Remove a file's rule when the file moves off the deprecated package or off zerolog, and lower the budget.
6. Check the behaviour changes of the beta audit fixes that reach a v0.22.0 service ([CHANGELOG.md](CHANGELOG.md), Security and Changed):
   - `modules/apisec` now matches requirements as chi does (`apisec.MatchChi()`). A test or a service that calls `apisec.NewResolver(doc)` itself on a chi router passes `apisec.MatchChi()`; without it the resolver matches as `http.ServeMux` and fails on paths that conflict there. Refuse a request the resolver does not match.
   - The resolver no longer agrees with the request validator on a wrong method. v0.22.0 matched with kin-openapi's router, the router of the request validator: `PUT /flows/search`, with only `POST /flows/search` and `PUT /flows/{id}` documented, matched nothing. The resolver now matches as the router that serves the request, chi with `MatchChi` or `http.ServeMux` without it, and both let `/flows/{id}` match `/flows/search`: the request resolves to `PUT /flows/{id}` and its requirements. An authentication middleware that runs before the request validator then answers 401 or 403 to an anonymous or unauthorized caller, where the validator answered 400 "method not allowed". Check the validator's router (kin-openapi `FindRoute`) before the resolver, and refuse a request it does not match with the validator's own answer. Echopoint's `WithAuth` does this: its golden contract test `routing/unknown-method-on-api-path` failed with 401 until it did.
   - `pkg/httputil/errorenvelope` and `StrictErrorHandler` write a stream error frame without a second status once the stream started (behind `core/log.HTTPMiddleware` only).
7. Run the repository and integration suites. Echopoint's `cmd/it/repository` suite runs in no CI check, so run it by hand.

Each later step is a separate service pull request, with the golden HTTP suite before and after: logging with `LOG_WIRE=legacy`, typed config, and the move of each module to nano. When a service moves to typed config, it renames the keys of its committed YAML to the `config:` names (`dbname` becomes `db`, `basePath` becomes `base_path`): the `yaml:` tags of the nano `Config` types serve only the deprecated fx loader, `core/config` does not expand `${VAR}`, and it rejects a secret in a file layer (see [docs/modules.md](docs/modules.md#differences-from-the-fx-modules)). The HTTP error path keeps the legacy envelope through `pkg/httputil/errorenvelope`: a service on `core/log` passes `errorenvelope.New(...).RequestError` and `ResponseError` to its strict server (chi or nano), and the router's `NotFound` and `MethodNotAllowed` handlers from the same `Writer`. Before it adopts generated validation, it updates the gate assertions on kin-openapi message text (design C3). Its PR lists the router differences from chi in [docs/http-boundary.md](docs/http-boundary.md#routing). When a service moves to `nano.Main`, set `stop_grace_period` in its stack to at least `StopTimeout + StopGrace × Stoppers + 5s` (30s for echopoint and anchor with the 15s default). Docker's default is 10s. `APP_DRAIN_DELAY` is counted inside `StopTimeout`: when the service sets it (about 10s behind Traefik), raise `APP_STOP_TIMEOUT` by the same amount and keep `shutdown_timeout` below `StopTimeout − DrainDelay`. Start fails when `DrainDelay` leaves the Runners less than `StopGrace` (1s) of `StopTimeout`. A service on fx that moves a module whose constructor dials (`nanopg.NewDB`, `nanocache.NewStore`, `nanolock.NewClient`) provides the context with `nanofx.Context(signalCtx)`; one that moves tracing registers both `nanofx.Lifecycle[*nanotrace.Provider]` and `nanofx.Lifecycle[*nanotrace.Installer]`. A `Config` built by hand, in a test or an `Override`, starts from the module's `DefaultConfig()`. A service that moves its cache to `redis/nanocache` starts cold for the keys whose parts hold `:` or `\`, which `nanocache` escapes; the other keys do not change. Before the move, list every handler that can outlast `shutdown_timeout` (SSE streams, long polls, synchronous waits such as `Prefer: wait`). Each selects on `nanoserver.Draining(r.Context())` and ends its response when the drain starts; otherwise every rollout cuts the open ones at `shutdown_timeout` and the proxy answers 502 ([echopoint postmortem](https://github.com/nanostack-dev/echopoint/blob/main/docs/postmortems/2026-11-23-runner-long-poll-cut-by-rollout-drain.md)). `APP_DRAIN_DELAY` does not cover them: a request that arrives during the delay still has to end inside `shutdown_timeout`.

Anchor pins v0.20.0. Read the v0.21 and v0.22 notes first.
