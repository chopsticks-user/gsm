# Design

Why gsm is built the way it is, what it deliberately doesn't do, and what the planned features look like. The order they come in is in [roadmap.md](roadmap.md). For how the pieces work, see [architecture.md](architecture.md).

## Goals

gsm manages self-hosted game servers on one machine, for someone who runs a few servers for friends rather than a hosting business:

- **Several servers per game,** each with its own config, saves and port, managed by name.
- **Nothing to lose.** Config changes are versioned, saves are snapshotted automatically, and a reinstall or game update can't destroy either.
- **One binary on Linux, Windows and macOS,** with no runtime, daemon or service to set up.
- **Off-machine backup and full recovery** on a fresh machine (planned, [#14](https://github.com/chopsticks-user/gsm/issues/14)).

## Non-goals

- **Supervising servers.** gsm doesn't restart a crashed server or schedule restarts. A systemd timer, cron job or Task Scheduler entry calling `gsm start` covers that without a daemon.
- **Hosting at scale:** clusters, containers per server, web panels, billing.
- **Game mods and plugins.**
- **Games without a dedicated server** that steamcmd can install.

## Principles

1. **No daemon.** gsm starts a server and exits; later commands find the server again through a state file. There is no service to install, keep running or secure, and gsm can be upgraded at any time without touching running servers. One exception, on Windows only: a server's Job Object can only be found by name while some process holds a handle to it, and the launched process may exit before its children, so gsm starts a tiny holder (a copy of itself) per server that keeps the handle and exits when the job's last process does. It supervises nothing and stores nothing; if it dies, gsm falls back to `taskkill`. Rejected: keeping the handle in the launched process (lost when a launcher exits, the very case the job is for) and a permanent named object (needs a privilege normal users lack).
2. **The install is disposable.** User data lives outside the steamcmd install and is linked into it, so reinstalling or validating can't touch it. This invariant comes from `scripts/palworld.sh`'s `link_to`, the script gsm grew out of.
3. **Text goes to git, binaries go to the store.** Configs are small text files where diffs and history help, so they go in git. Saves are large binaries rewritten in full, which would bloat git without limit, so they go to a content-addressed, deduplicated, compressed store.
4. **Crash-safe writes.** Every state, metadata and snapshot file gsm writes goes to a temp file first and is renamed into place, so a crash leaves the old version or the new one, never half a file. A snapshot exists only once its record is written. ([Atomic writes](architecture.md#atomic-writes) lists the exceptions.)
5. **Never guess with user data.** When two copies of a world exist, gsm stops and asks the user to merge, rather than picking one.

## Decisions

| Decision | Chosen | Rejected, and why |
|---|---|---|
| Language | Go: one static binary, easy cross-compiling, a good standard library for processes and files | Bash (what palworld.sh is): Linux only, fragile process handling. Python: needs a runtime. |
| Game definitions | Compile-time Go values in `internal/game`; adding a game means adding a value and rebuilding | Runtime manifests (TOML files in a `games/` folder): a parser, override rules, load-time validation and backup handling, which only pay off once many people add games |
| Addon definitions | Built in, like games | A plugin system, for the same reason |
| Supervision | No daemon; detached processes in their own process group, found through a state file | A daemon or service: something to install, run and secure on three OSes |
| Identifying a server | PID + process start time + instance name, plus the process group | `pgrep -f` by binary path (palworld.sh): can't tell two instances of a game apart, and matches unrelated processes. A PID alone: reused after exit or reboot. |
| Stopping a server | Signal the whole process group | Signal the launched PID: misses the real server when a wrapper (`steam-run`, `PalServer.sh`) runs it as a child |
| Config history | One git repo per instance, through the `git` CLI | A Go git library: a large dependency for a few commands. Snapshotting configs with saves: loses diffs and messages. |
| Save history | Content-addressed store with whole-file dedup and zstd | Git or Git LFS: unbounded growth for binaries rewritten in full. Chunk-level dedup: saves like Palworld's `Level.sav` are already compressed and rewritten entirely, so chunks would rarely match. Plain copies: no dedup for unchanged files. |
| History shape | One straight line per instance; `restore --into` forks a new instance | Branches inside an instance: more concepts than a game server needs |
| Restore | Safety snapshot, stage, verify hashes, swap | Overwriting in place: a failed restore would destroy the live world |
| Data root | Per-OS user data folder (`XDG_DATA_HOME`, Application Support, `%LOCALAPPDATA%`) | `%APPDATA%`: the roaming profile, which can sync gigabytes between machines |
| Data outside the install | Linked in: symlinks on Unix, directory junctions on Windows (no admin needed) | Copying in and out: slow and loses data on a crash. Windows symlinks: need admin or developer mode. |
| CLI parsing | Standard library `flag`, with a helper that allows flags after positional arguments | A CLI framework: a dependency for what `flag` does |
| Dependencies | Standard library first. Approved modules: `github.com/BurntSushi/toml` (instance.toml), `github.com/klauspost/compress` (zstd). Any other module needs approval. | |
| Servers that save in the user's home | Each instance gets its own home folder, set through `HOME` or `USERPROFILE`, with the saves path linked to `saves/` | Linking the user's real save folder: one folder for every instance, and it may hold the user's own worlds. A system user per instance: needs root. |
| Create or load the world | gsm decides before each start from what is in `saves/` | Leaving it to the user: a forgotten switch starts an empty lobby, and after `save restore` it would have to be flipped by hand. Passing it once at `create`: wrong again after the first save. |
| StarRupture's remote management | Off, with no option to turn it on | On by default, as the game ships it: anyone who reaches the port could save or replace the world without a password. |
| Saving Satisfactory and StarRupture before a stop | Not done: their own autosaves apply | Both can be told to save through an API that takes commands without a password from the same machine only (tested: `FG.DedicatedServer.AllowInsecureLocalAccess`, and StarRupture's remote management bound to 127.0.0.1). Any local program could then control the game, and so could anyone coming through a tunnel such as playit, which looks local too. |
| Autosave interval | 120 s for new Satisfactory and StarRupture instances, since neither saves on stop | The 300 s Satisfactory ships with: more to lose. Much shorter: large worlds stutter on each save, and the autosave history covers less time. |
| Extra ports | A fixed offset from the instance's port | A setting per port: more to store, show and check for clashes, for ports nobody needs to pick |
| Platforms | A game supports an OS exactly when it has a launch entry for it; `create` refuses others | Pretending to support macOS for games that ship no macOS server |

### Compared with palworld.sh

`scripts/palworld.sh` is the NixOS-only script gsm grew out of, kept for reference:

| | palworld.sh | gsm |
|---|---|---|
| Platforms | Linux (NixOS) | Linux, Windows, macOS |
| Instances | one | any number, names unique across games |
| Finding the server | `pgrep -f` by binary path | state file + start time + process group |
| Stopping | `pkill` by name | signal to that instance's group only |
| Config history | none | git, auto-commit on start |
| Saves | none | deduplicated snapshots, automatic on stop/update/restore |
| Data safety | `link_to` | the same logic, plus atomic writes everywhere |
| Shipping | needs bash, procps, coreutils | one binary |

## Planned features

These follow the same design but aren't built yet. Each has an issue; which release brings it, and why in that order, is in [roadmap.md](roadmap.md).

- **Instances** ([#9](https://github.com/chopsticks-user/gsm/issues/9)): `gsm remove <name>` refuses while running, confirms, and keeps the instance's snapshots. `gsm import <game> <name> --config DIR --saves DIR` adopts an existing server's data, for example palworld.sh's.
- **Config:** `config edit` opens your editor and `config restore <rev>` checks out an old revision ([#10](https://github.com/chopsticks-user/gsm/issues/10)); `config remote` pushes an instance's config repo to a git remote ([#43](https://github.com/chopsticks-user/gsm/issues/43)).
- **Snapshots** ([#11](https://github.com/chopsticks-user/gsm/issues/11)): `save show` and `save diff` inspect records; `save verify` re-hashes every object to detect disk corruption; `save restore --into <new>` forks a new instance; `pin`, `tag` and `annotate` edit records, and pinned snapshots survive pruning; `save prune` applies the retention policy to records, then deletes objects no remaining record mentions.
- **Games:** a save-flush method per game (for Palworld, its REST API `/v1/api/save`) so snapshots of a running server are consistent ([#8](https://github.com/chopsticks-user/gsm/issues/8)).
- **Updates** ([#12](https://github.com/chopsticks-user/gsm/issues/12)): `gsm update --all`.
- **Unattended running:** log rotation ([#45](https://github.com/chopsticks-user/gsm/issues/45)), and port checks against other programs, not only other instances ([#46](https://github.com/chopsticks-user/gsm/issues/46)).
- **Addons** ([#13](https://github.com/chopsticks-user/gsm/issues/13)): exercising the playit tunnel for real.
- **Off-machine backup and recovery** ([#14](https://github.com/chopsticks-user/gsm/issues/14)):

  ```
  gsm remote add ...        # local path, SFTP or S3-compatible
  gsm remote push
  gsm recover
  ```

  A remote holds a copy of the snapshot store, each instance's config repo and the instance definitions. gsm pushes automatically after each snapshot; a failed push warns but doesn't fail the snapshot. Objects are named by hash and never change, so a push uploads only objects the remote lacks, plus new records. Data sent to cloud targets is encrypted. Secrets (admin passwords, the playit env file) are never uploaded. `gsm recover` on a fresh machine fetches instance definitions, clones config repos, reinstalls each server (`server/` was disposable anyway), restores the latest snapshots, recreates the links, and lists the secrets to enter again.

## Known limitations

- **No save flush:** a snapshot of a running server may miss recent progress. Snapshots taken on `stop` are consistent.
- **StarRupture doesn't save on stop:** it exits at once and keeps only its last save, and with nobody connected it never saves. Only a player or its remote management, which gsm keeps off, can make it save.
- **Satisfactory doesn't save on stop:** it keeps only its last autosave. On Linux it exits cleanly on SIGINT; on Windows, Ctrl+Break leaves it hanging in its own exit with one spinning thread, so gsm kills it after 10 s. See the decision on saving before a stop above.
- **Graceful shutdown:** it's unverified whether Palworld saves on SIGTERM. If it doesn't, up to the last autosave interval of progress can be lost on stop.
- **Port checks:** port assignment checks only other gsm instances, not other programs. Palworld's optional REST API defaults to port 8212, the same port a second instance gets by default.
- **Secrets in git:** `AdminPassword` lives in `PalWorldSettings.ini`, and Enshrouded writes random passwords for its user groups into `enshrouded_server.json` on its first start; the local config repo tracks both. Satisfactory keeps its passwords in `ServerSettings.<port>.sav`, so they are in its snapshots. StarRupture's two password files, encrypted by the game, are in `config/` and so in the repo. That must be solved before remotes exist.
- **Snapshot growth:** nothing prunes snapshots yet, and Palworld keeps its own world backups inside `saves/`, which gsm snapshots too.
- **Log size:** `logs/server.log` grows forever.
- **Windows:** the unit tests run on Windows in CI, and every game passes its real-server smoke test on a GitHub Windows Server runner (`smoke-windows.yml`, run before a release). That runner is an admin session; a desktop without admin rights or Developer Mode is untested. Games with a single config file need file symlinks there (Developer Mode or admin): a hard link, which needs neither, would split into two copies on gsm's atomic writes and git checkouts, so gsm refuses rather than fall back to one.
- **Power loss:** the folder isn't `fsync`ed after an atomic rename, so a power cut can lose the latest write (never corrupt it).

## Open questions

- **Retention policy format** for `instance.toml`. Blocks `save prune` ([#11](https://github.com/chopsticks-user/gsm/issues/11)). `instance.toml` already has a `[retention] keep` stub that nothing enforces.
- **Secrets:** where secrets live locally, and how they're re-entered after `recover`. Blocks remotes ([#14](https://github.com/chopsticks-user/gsm/issues/14)).
- **Encryption scheme** for cloud remotes.
- **Dependencies for remotes:** an SFTP client, an S3 client and an encryption library each need approval ([#14](https://github.com/chopsticks-user/gsm/issues/14)).
