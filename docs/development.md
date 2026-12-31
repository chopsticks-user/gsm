# Development

How to build, test and change gsm. For how the code is organized, see [architecture.md](architecture.md); for why, see [design.md](design.md).

## Dev environment

The repo ships a Nix flake with the toolchain: Go, gopls, gcc (the race detector needs cgo), govulncheck and just.

```
nix develop            # a shell with the toolchain
nix develop -c <cmd>   # one command inside it
```

The flake is at the repo root. Nix copies only the files git tracks (never the `.go/` cache), so `git add` a new file before the flake, or the package build, can see it.

Entered from inside the repo, the shell keeps Go's module and build caches in a gitignored `.go/` at the repo root instead of `~/go` and `~/.cache/go-build`, and sets `GOFLAGS=-modcacherw` so `.go/` can be deleted normally. Entered from outside a git repo, it warns and leaves Go's defaults.

`nix run .#install` adds a desktop entry, "Code (gsm)", that opens the repo in VS Code inside the shell, so gopls and the Go extension see the toolchain. Its integrated terminals open your login shell (recorded at install time; run the install again after changing it) with the dev shell's environment, instead of the dev shell's bash. `nix run .#uninstall` removes it. The entry is written to `~/.local/share/applications`; on an impermanent home it survives a reboot only if that folder is persisted. Close every VS Code window before using it, since `code` hands the folder to a running instance, which keeps its old environment.

Without Nix, any Go matching the `go` line in `go.mod` works; you'll also need gcc for `-race`.

Tools gsm calls at runtime come from the host, not the flake: `git`, `steamcmd`, and on NixOS `steam-run`; `podman` for the playit addon.

## Common commands

The `justfile` has recipes for the commands below; inside the dev shell run `just <recipe>`, or from outside it `nix develop -c just <recipe>`. `just` alone lists them.

| Recipe | Runs |
|---|---|
| `just build` | `go build -o build/ ./cmd/gsm` |
| `just install [dir]` | builds gsm with its `git describe` version into `dir` (default `~/.local/bin`) |
| `just test` | `go test -race ./...` |
| `just coverage` | coverage of `cmd/` and `internal/` by every test, into `build/coverage/` ([Coverage](#coverage)) |
| `just verify` | `scripts/verify.sh` (what CI runs) |
| `just fmt` | `go fmt ./...` |
| `just vuln` | `govulncheck -test ./...` for Linux, Windows and macOS, as CI does |
| `just smoke [--hold]` | `scripts/smoke-palworld.sh` |
| `just smoke-enshrouded [--hold]` | `scripts/smoke-enshrouded.sh` |
| `just smoke-satisfactory [--hold]` | `scripts/smoke-satisfactory.sh` |
| `just smoke-starrupture [--hold]` | `scripts/smoke-starrupture.sh` |
| `just release-build <version>` | `scripts/release-build.sh` |
| `just release-notes <version>` | `scripts/release-notes.sh` |
| `just clean` | removes `build/` |

The sections below give the full commands and what each one does.

## Build

```
nix develop -c go build -o build/ ./cmd/gsm
nix develop -c env GOOS=windows go build -o build/ ./cmd/gsm
nix develop -c env GOOS=darwin GOARCH=arm64 go build -o build/gsm-darwin-arm64 ./cmd/gsm
```

All build output goes to the gitignored `build/`. Release binaries for every OS and CPU go to `build/release/` (see [Releasing](#releasing)). `gsm version` prints the version, the commit and the Go version; a build without a release version says `dev`, and a build from uncommitted changes marks the commit `-dirty`.

## Verify

One command runs everything a change must pass:

```
nix develop -c scripts/verify.sh
```

It syntax-checks the shell scripts in `scripts/`, checks `gofmt` on every package, runs `go vet` for Linux, Windows and macOS, and runs `go test -race ./...`, which includes the suites in `tests/`. CI runs the same command. Run it before and after a change, and before merging.

## Tests

- **Unit tests next to the code.** A package's tests sit beside it in `<file>_test.go` files; Go runs tests only from files ending in `_test.go`. Only the suites that drive the gsm binary live in `tests/` ([below](#suites-that-drive-the-gsm-binary)).
- **Real filesystem, no mocks.** Tests work in throwaway folders: `t.TempDir()`, or for the suites in `tests/`, a folder outside `/tmp` on NixOS ([below](#suites-that-drive-the-gsm-binary)).
- **Fake processes by re-running the test binary.** A package's `TestMain` checks an environment variable and, when set, acts as a fake instead of running tests: an obedient server (exits on SIGTERM), a stubborn one (ignores it), a wrapper that starts a child like `PalServer.sh` does, optionally exiting early like `steam-run`, or a fake steamcmd. See `internal/proc/proc_test.go`. This works the same on every OS. A fake that gsm finds on `PATH` by name, like `podman`, is a copy of the test binary under that name, and `TestMain` picks the role from `os.Args[0]` (see `internal/addon/addon_test.go`); a copy works on Windows, where shell shims don't. Set `GORACE=atexit_sleep_ms=0` for fakes run many times: under `-race` each process otherwise sleeps 1 s at exit.
- **OS branches as parameters.** Code like `$GSM_HOME` resolution takes the OS name and environment as arguments, so one machine can test every branch.
- **Per-OS tests** go in `*_unix_test.go` or `*_windows_test.go`, next to the code.

### Suites that drive the gsm binary

`tests/` holds the suites that run gsm the way a user does, one package per suite: `tests/e2e` drives whole user journeys, and `tests/integration` checks one cross-process guarantee at a time. Each suite's `TestMain` calls `harness.Main` from `tests/internal/harness`, which builds gsm from `cmd/gsm` once per suite run (with `-race` when the tests run with `-race`, so the race detector watches gsm too) and gives every test a throwaway home. No network, Steam or game is involved. The test binary plays the fakes, chosen by `GSM_TEST_ROLE`: a fake steamcmd that lays out a Palworld- or Satisfactory-shaped Linux install or an Enshrouded- or StarRupture-shaped Windows one (and refuses the wrong platform for any of them), and a fake server (started through a `PalServer.sh` that by default runs it as a child, like the real one) that rewrites a save every 100 ms and writes a final save on SIGTERM. Shell shims named `steamcmd`, `steam-run`, `podman` and `wine` come first on `PATH`, so gsm runs as in production; `podman` always fails, so no container is ever started, and `wine` runs the fake server as Enshrouded, which saves only on SIGINT. `GSM_TEST_*` variables passed to gsm reach the fakes and change their behavior (a crash at start, a server that exits by itself, a `PalServer.sh` that starts the server in the background and exits like `steam-run`, a steamcmd that fails or clobbers the saves link); `fakes.go` lists them. Each test gets its own `HOME`, keeps its data outside `/tmp` on NixOS, and stops every server it started, even when it fails; a fake server also exits on its own after two minutes, in case a test dies without its cleanup. The tests in a suite run in parallel. The fakes need a POSIX shell and stand in for the Linux launches, so the suites build only on Linux.

`go test` reuses a cached pass until the test binary or a file the test read changes. The suites don't import `cmd/gsm`, so the harness reads the source files of the gsm build (what `go list -deps` reports for `cmd/gsm`, plus `go.mod` and `go.sum`) and the variables it depends on (`GOFLAGS`, `CGO_ENABLED`, `GOEXPERIMENT`), and a change to any of them runs the suites again. `go test -count=1` runs any test again regardless.

`tests/e2e` covers:

- `lifecycle_test.go`: one Palworld server through its whole life: create (with a port conflict), start, `status --json`, `config diff`, restart with its auto-commit, a live snapshot, stop, restore over a corrupted save, update to a new build, and `addon add|remove`
- `wine_test.go`: Enshrouded under Wine: the Windows build, the config file linked with each instance's `queryPort`, a hand-edited port put back, the per-instance Wine prefix, and stop by SIGINT with the server's final save
- `satisfactory_test.go`: Satisfactory: two instances with their own port pairs (and clashes with other games' ports in both directions), saves through each instance's home folder, the user's own save folder left alone, and a restore after the home folder is deleted
- `starrupture_test.go`: StarRupture under Wine: the settings file gsm writes, a world created on the first start and loaded on later ones and after a restore, the password file kept in `config/`, the remote management off, a refused start when the world's save is missing, and `SaveGameName` put back
- `run_test.go`: `gsm run`: output on the terminal and in the log, Ctrl+C running the stop sequence with its snapshot, a server exiting by itself, and refusing a server already running in the background
- `failures_test.go`: a server crashing at start (error, no state left, its error in `gsm logs`), a deleted `server/` reinstalled by `update` with saves and config untouched, and a saves link that steamcmd replaced with a folder holding files, which `update` and `start` refuse until the user removes it

`tests/integration` checks one guarantee at a time where gsm meets the OS or another process:

- `process_test.go`: a launcher that starts the server in the background and exits, like `steam-run` (CI never runs `steam-run`): `status` finds the server by its process group and `stop` ends the group; and several instances at once with `start --all` and `stop --all`, each on its own port, a repeated `start --all` changing nothing, and one broken instance not keeping the others from starting
- `store_test.go`: the store lock between processes: a snapshot waits, writing nothing, while the test process holds the lock (through `internal/store`, playing another gsm), and four snapshots started together all succeed and leave a store the newest restores from
- `create_test.go`: a create whose install fails twice (steamcmd plus its retry) leaves no instance folder, so the name stays free

An earlier end-to-end run like this found two bugs unit tests had missed: the early-exiting `steam-run` wrapper, and `steam-run` hiding `/tmp`. Behavior that spans processes deserves a step in these suites.

On NixOS, keep test data out of `/tmp` when a test starts a server through `steam-run`, which hides `/tmp` from the server.

### Coverage

```
nix develop -c just coverage
```

Measures how much of `cmd/` and `internal/` every test exercises, including the gsm processes the suites in `tests/` start, which a plain `go test -cover` can't see. It runs each test once (no cache, no race detector, which stays verify's job): unit tests write raw counters with `-test.gocoverdir`, and `GSM_TEST_COVERDIR` makes the harness build gsm with `-cover` and run it with `GOCOVERDIR`, so `go tool covdata` merges both (Go's [coverage for integration tests](https://go.dev/doc/build-cover)). It prints the coverage per package and in total, and writes `build/coverage/coverage.out` (a text profile) and `build/coverage/coverage.html`, replacing the previous run's output. A failing test prints the test output and no total; skipped tests (the suites skip without git) are listed, since they lower the numbers without failing. Code that runs only in a process the tests kill, or in a fake that re-runs a test binary, writes no counters and reads as uncovered. `GSM_TEST_COVERPKG` names the measured packages for both kinds of test. The suites build only on Linux, so on macOS the numbers cover the unit tests only. There's no coverage threshold or CI gate.

### Smoke test against the real server

```
nix develop -c scripts/smoke-palworld.sh [--hold]
nix develop -c scripts/smoke-enshrouded.sh [--hold]
nix develop -c scripts/smoke-satisfactory.sh [--hold]
nix develop -c scripts/smoke-starrupture.sh [--hold]
```

Repeats the lifecycle against the real Palworld dedicated server: it downloads it (about 5 GB) into a throwaway home under `~/.cache`, creates the instance on port 8213 (not the default, so the test shows the server takes `-port`), edits `ServerName` in the seeded settings, waits for the server to listen and save, checks the edit survived, snapshots, stops, restores over a corrupted `Level.sav` and checks the hash, starts again, and updates. The throwaway home, `gsm-smoke-XXXXXX` under `$XDG_CACHE_HOME` (default `~/.cache`), is deleted at the end, also on failure; only a run killed before its cleanup (SIGKILL, power loss) leaves it behind, and `rm -rf "${XDG_CACHE_HOME:-$HOME/.cache}"/gsm-smoke-*` removes it. `--hold` pauses while the server runs, so you can connect with a game client. It needs steamcmd (plus `steam-run` and `steamclient.so` on NixOS), `ss` and a free UDP port 8213. On Linux it runs only by hand, before a release, since it needs a real Steam download and server. The scripts source `scripts/smoke-lib.sh` for the throwaway home, the helpers and the failure diagnostics.

`smoke-enshrouded.sh` does the same for Enshrouded under Wine: it creates an instance (about 7.6 GB), checks the config file is linked and its `queryPort` is 15637, waits for UDP 15637 and the first save, checks the server kept the link and the port, stops with SIGINT and checks a save was written on the way out, restores over a corrupted save and starts again, creates a second instance and checks it gets and listens on 15638, and updates. It needs `wine` and `ss` too, and free UDP ports 15637 and 15638.

`smoke-satisfactory.sh` runs Satisfactory natively (two installs, about 3 GB each on Linux and 15 GB on Windows) on ports 7787 and 8898. It claims the server and creates and saves a world through the server's HTTPS API, so it needs `curl` but no game client, then checks the saves are in the instance and nowhere in the user's own Satisfactory folder, stops, restores over corrupted saves, starts again without the instance's home folder, and runs a second instance on 7788 and 8899 beside the first.

`smoke-starrupture.sh` runs StarRupture under Wine (two installs, about 22 GB each) on UDP 7797 and 7798. It checks that the first start creates a world, that the remote management isn't listening and that a stop writes no save. Only a player or the remote management can make the server save, so the script then runs the installed server once without gsm, on port 7799 with the remote management on, and has it save. After that it checks that gsm loads that world, stops, restores over a corrupted save, starts on the restored world, and runs a second instance beside the first. It needs `wine`, `ss` and `curl`, and TCP 30020 free.

On Windows, the same scripts run under Git Bash against the native servers: they check UDP ports with PowerShell instead of `ss`, build `gsm.exe`, and skip the Wine check. `.github/workflows/smoke-windows.yml` installs steamcmd and runs them all on `windows-latest`. Start it from the Actions tab (Smoke (Windows), Run workflow) or with `gh workflow run smoke-windows.yml`; it also runs on pull requests that change the workflow, the smoke scripts, or the code that installs, launches and stops servers. When a smoke test fails, it prints `gsm status`, the tail of each server log and, on Windows, the server processes and UDP ports, before deleting its throwaway home.

### CI

`.github/workflows/ci.yml` runs verify through the flake on `ubuntu-latest` for every pull request and every push to `main`, the same command as locally. Alongside it, the `test` job runs `go test ./...` on `windows-latest` and `macos-latest` with the Go from `go.mod` (`actions/setup-go`), since the flake doesn't run on Windows. The race detector and the suites in `tests/`, which build only on Linux, stay in the Linux job. Tests that need Unix signals live in `*_unix_test.go`; a fake server that must survive a stop request catches the signal and drops it, since `signal.Ignore` on Windows lets Ctrl+Break end the process.

After verify, the Linux job runs `govulncheck -test ./...` for Linux, Windows and macOS, which fails on a known vulnerability in code gsm actually calls, tests included (one in a dependency function gsm never calls is reported but doesn't fail). It needs the network for the vulnerability database, so it's a CI step rather than part of verify. CI also runs weekly on a schedule, so a vulnerability published against unchanged code shows up without a pull request. Run it locally with `nix develop -c govulncheck -test ./...`.

Dependabot (`.github/dependabot.yml`) opens weekly pull requests for Go module and GitHub Actions updates, one grouped PR per ecosystem, which CI checks like any other.

GitHub also checks the repo on its own, outside the workflows: Dependabot alerts and security-fix pull requests for vulnerable dependencies, secret scanning with push protection (a push containing a token or key is rejected), and CodeQL code scanning of the Go code and the workflows. Findings show under the repo's Security tab; vulnerabilities reported privately ([SECURITY.md](../SECURITY.md)) land there too.

Two things nothing updates automatically, and both have the same fix:

- **A vulnerability in Go's standard library.** govulncheck checks the standard library of the Go the flake provides, so a stdlib advisory fails CI on every PR, even ones that touch no Go code, until a newer Go is in the flake.
- **A Dependabot PR that raises `go.mod`'s `go` line** past the flake's Go fails, since the flake's Go doesn't download newer toolchains. If it goes past the stable nixpkgs Go, the stable package build fails too and `nix flake update` can't fix it: that bump drops consumers on stable nixpkgs, so decide it deliberately (and update the Go version in the README).

The fix is updating the flake inputs (`flake.lock`), which Dependabot doesn't support: `nix flake update`, then verify and open a PR.

### Nix package

`flake.nix` also builds gsm as `packages.<system>.default` (`buildGoModule`, version from the commit, tests left to verify) and exposes `overlays.default`, which adds the same derivation as `gsm-cli` to a consumer's `pkgs`, built with their nixpkgs and Go (not `gsm`: nixpkgs has that, the libgsm audio codec). `checks.<system>.overlay` fails if the overlay adds an attribute nixpkgs already has; `nix flake check` runs it, and CI builds it on x86_64-linux against the locked and the stable nixpkgs. `go.mod`'s `go` line is the oldest Go consumers can build with, so keep it at or below the stable nixpkgs Go; CI builds the package against the current stable nixpkgs (bump the `nixos-YY.MM` branch in `ci.yml` at each NixOS release). `gsm version` from it shows `dev` and the commit. CI builds it on every PR. `vendorHash` is the hash of the Go module dependencies, so it changes whenever `go.mod` or `go.sum` do: run `scripts/update-vendorhash.sh` after changing dependencies, and commit the result.

Dependabot's Go module PRs get the fix automatically: `.github/workflows/vendorhash.yml` runs the script on them and pushes the new hash. It pushes with `VENDORHASH_TOKEN`, a fine-grained personal access token (or GitHub App token) limited to this repository with Contents: read and write, stored as an **Actions** secret (the workflow uses `pull_request_target`, which runs in the base branch's context). The workflow runs the base branch's copy of the script on the PR's checkout and hands the token only to the final push. The default `GITHUB_TOKEN` won't do: its pushes don't trigger CI, so the PR's required checks would never run on the fix. Once it has pushed, Dependabot stops rebasing that PR on its own.

## Adding a game

1. Add a `game.Game` value in `internal/game/game.go` (like `Palworld`) and append it to the `all` list there: Steam app ID, a launch entry per supported OS (command, config dir and saves dir inside the install, written with `/`; `HomeSaves` if the server saves in its user's home folder instead), the args template with its defaults, the default port and any extra ports, the stop timeout, and an optional default config file (one from the install, or the text itself).
2. If the game needs something the model lacks (a different launcher such as Wine, a config format gsm must edit, a save-flush method), extend the model in `internal/game` and the code that uses it in `cmd/gsm`, keeping existing games unchanged. Extend `validate` in `internal/game/game_test.go` to check the new fields.
3. Run the tests: `TestBuiltinGamesAreValid` checks every game in `all` (names, app ID, platforms, paths that stay inside the install, config and saves dirs that don't overlap, port, stop timeout, every placeholder has a default and every default is used). Check the result with `gsm game show <game>`, then run the whole lifecycle against a real install: `create`, `start`, `status`, `stop`, `save restore`, `update`.
4. Document the game in [guide.md](guide.md) and any new limitation in [design.md](design.md#known-limitations).
5. Add the game's default config to [examples/](../examples) as `examples/<game>/<file name in config/>`, with generated secrets replaced by placeholders, and list it with its server build in `examples/README.md`.

## Versioning

gsm follows [Semantic Versioning](https://semver.org) with a `v` prefix: `v0.1.0`, `v0.1.1`, `v1.0.0`; `v0.2.0-rc.1` for a pre-release.

**Minor versions are planned; patch versions aren't.** Each minor release is a GitHub milestone with one theme and exit criteria in [roadmap.md](roadmap.md). A patch release fixes what's already released, when a fix can't wait for the next minor.

| | Before 1.0 | From 1.0 |
|---|---|---|
| Major `X.0.0` | (stays 0) | a breaking CLI change, or an on-disk format change that needs a migration |
| Minor `0.X.0` / `1.X.0` | one milestone's capability; may change the CLI or on-disk formats, noted in the CHANGELOG | new features, backwards compatible |
| Patch `0.x.Y` / `1.x.Y` | fixes only | fixes only |

**Patch rule.** A patch fixes a regression or a bug in a released feature. It never adds a feature or changes the CLI or an on-disk format. Cut one when a fix for a `P0` or `P1` issue lands (see [Labels](#labels)); `P2` and `P3` fixes wait for the next minor. Patches have no milestones.

Patches come from a release branch, not `main`, because `main` already carries unfinished work for the next minor:

1. The fix goes to `main` first, through the normal issue and pull request.
2. The first patch of a minor creates its branch, `release-X.Y`, from that minor's last tag, for example `git switch -c release-0.1 v0.1.0`, and pushes it. Later patches of the same minor reuse it.
3. Cherry-pick the fix onto the release branch (`git cherry-pick -x <commit>`) in a pull request against `release-X.Y`, and add the patch's CHANGELOG section there.
4. Tag the release branch's merge commit and push the tag, as in [Releasing](#releasing). The release workflow accepts a patch tag `vX.Y.Z` on its own `release-X.Y` branch, and doesn't mark it as the latest release unless it's also on `main`.
5. Bring the CHANGELOG section to `main` by cherry-picking that one commit, so `main` keeps the full history and the section is written once.

**Milestones.**

- There's one milestone per minor version, plus v1.0.0. Its description is a one-line theme; the full theme, order and exit criteria live in [roadmap.md](roadmap.md), and the milestone holds the issues.
- An issue joins a milestone when it's needed for that milestone's exit criteria, not just because it would be nice. Issues that fit no theme stay without a milestone and are listed under Not planned in roadmap.md.
- An issue that won't make its release moves to the next milestone; if that changes what the release delivers, roadmap.md changes in the same step.
- A release is cut when its milestone has no open issues and its exit criteria hold.

## Releasing

What a version number means is in [Versioning](#versioning). To cut a release:

1. For a minor release: every issue in its [milestone](https://github.com/chopsticks-user/gsm/milestones) is closed, its exit criteria in [roadmap.md](roadmap.md) hold, and CI is green on `main`. For a patch: the fixes are cherry-picked onto `release-X.Y` (see [Versioning](#versioning)).
2. Run the smoke tests with a game client: `nix develop -c scripts/smoke-palworld.sh --hold`, `nix develop -c scripts/smoke-enshrouded.sh --hold`, `nix develop -c scripts/smoke-satisfactory.sh --hold` and `nix develop -c scripts/smoke-starrupture.sh --hold`, and connect to each server (UDP 8213, UDP 15637, port 7787, UDP 7797) while it holds. Then run the Windows smoke tests (`gh workflow run smoke-windows.yml`) and check every job passes.
3. In `CHANGELOG.md`, rename `## [Unreleased]` to `## [X.Y.Z] - YYYY-MM-DD`, start a new empty `## [Unreleased]` above it, update the links at the bottom, and merge that through a pull request. For a patch, the section goes on the release branch first (steps in [Versioning](#versioning)). A pre-release (`vX.Y.Z-rc.N`) can skip this: without a section of its own, its notes come from `[Unreleased]`.
4. Tag the merge commit on `main` (or on `release-X.Y` for a patch) and push the tag:
   ```
   git tag -a vX.Y.Z -m "gsm vX.Y.Z"
   git push origin vX.Y.Z
   ```
5. `.github/workflows/release.yml` then verifies the tagged commit, builds the binaries (`scripts/release-build.sh`), takes the notes from the version's CHANGELOG section (`scripts/release-notes.sh`, which fails if the section is missing) and publishes the GitHub release with every binary and `SHA256SUMS`. A tag with a `-` suffix becomes a pre-release. The release is created only after everything is built, and never overwrites an existing one.
6. Check the release page, download one binary, verify it against `SHA256SUMS`, and run `gsm version`.

If the workflow fails, fix the problem on `main` (and, for a patch, cherry-pick the fix onto `release-X.Y`), delete any release it left behind (`gh release delete vX.Y.Z`, in case an asset upload failed after the release was created), delete the tag (`git push --delete origin vX.Y.Z`, `git tag -d vX.Y.Z`), and tag again. The workflow also refuses a tag that's neither on `main` nor a patch on its own `release-X.Y` branch.

To try a release build locally: `nix develop -c scripts/release-build.sh v0.0.0-test`.

## Workflow

Every change that will be committed goes through a GitHub issue and a pull request:

1. **Issue first.** Each task, and each unrelated problem found along the way, gets an issue. Fixes inside a task's scope don't need their own.
2. **Branch** `issue-<n>-<slug>` from `main`. Never commit to `main` directly. Keep commits small, each passing verify.
3. **Verify** before and after the change.
4. **Pull request** against `main`, with the body: `Closes #<n>` lines, then Why, Changes, Verification and Notes.
5. **Review** the PR, fix what it finds, and record the findings in a PR comment.
6. **Merge** with a merge commit after approval, deleting the branch.

GitHub enforces the parts that matter:

- **`main` and `release-*`** can only change through a pull request whose `verify (Linux)`, `test (windows-latest)` and `test (macos-latest)` checks pass, and can't be deleted or force-pushed. Merges are merge commits only (squash and rebase are off), and merged branches are deleted automatically. Admins can override a failing check when merging a pull request, but can't push to these branches directly.
- **Release tags (`v*`)** can only be created by admins, and nobody can move or delete one, since pushing a tag publishes a release.
- **Pull requests from outside contributors** run CI only after a maintainer approves the run.

### Labels

| Label | Meaning |
|---|---|
| `type:bug` | something is broken |
| `type:feature` | new behavior |
| `type:chore` | maintenance: refactors, tooling, tech debt |
| `type:docs` | documentation only |
| `P0` | outage, data loss or security hole: drop everything |
| `P1` | a major feature broken with no workaround |
| `P2` | degraded, but a workaround exists |
| `P3` | minor or cosmetic |
| `needs-info` | waiting on answers from the reporter |
| `ready` | specified well enough to implement |

### Docs

Keep docs in step with code, in the same PR:

| Doc | Holds |
|---|---|
| [guide.md](guide.md) | using gsm: the walkthrough and command reference |
| [architecture.md](architecture.md) | how gsm is built: packages, data, formats, algorithms, per-OS behavior |
| [design.md](design.md) | why: goals, decisions and rejected alternatives, planned features, limitations, open questions |
| [roadmap.md](roadmap.md) | the releases ahead: theme, order and exit criteria per milestone |
| development.md | this file: dev environment, verify, tests, releasing, workflow |
| [examples/](../examples) | each game's stock default config for reference, with the server build it came from |
| [README.md](../README.md) | what gsm is, install, links into these docs |
| [CHANGELOG.md](../CHANGELOG.md) | what changed in each release |
| [CONTRIBUTING.md](../CONTRIBUTING.md) | how to report bugs, propose features and open pull requests (defers to this file) |
| [SECURITY.md](../SECURITY.md) | supported versions and private vulnerability reporting |
| [CODE_OF_CONDUCT.md](../CODE_OF_CONDUCT.md) | Contributor Covenant 2.1 and how to report conduct issues |

Each fact lives in one doc; the others link to it.
