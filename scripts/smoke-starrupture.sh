#!/usr/bin/env bash
# Smoke test against the real StarRupture dedicated server, run through Wine
# on Linux: the full gsm lifecycle with a real steamcmd download (about 22 GB
# per instance, two instances) in a throwaway home, deleted at the end, also
# on failure. Run it before a release:
#
#   nix develop -c scripts/smoke-starrupture.sh [--hold]
#
# --hold pauses while the server runs, so you can connect with a game client.
# Needs steamcmd (and steam-run plus steamclient.so on NixOS, for steamcmd),
# wine and ss (on Linux), git, curl, and free ports 7797 and 7798 (UDP), 7799
# and 30020 (TCP). On Windows (Git Bash) the server runs natively;
# .github/workflows/smoke-windows.yml runs it there.
server_procs='*StarRupture*'
port=7797
. "$(dirname "$0")/smoke-lib.sh"
inst="$home/instances/smoke"
json="$inst/config/DSSettings.txt"
save="$inst/saves/World/AutoSave0.sav"

world_hash() { (cd "$inst/saves" && find . -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1); }
has() { grep -Eq "\"$1\"[[:space:]]*:[[:space:]]*\"$2\"" "$json"; }
tcp_open() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }
# The server's own log of its current run. It reports its online session once
# in the lobby, and again when a world runs.
server_log() { cat "$1/server/StarRupture/Saved/Logs/StarRupture.log"; }
world_runs() { [ "$(server_log "$1" | grep -c 'UCrSessionSubsystem::OnUpdateSessionComplete GameSession bWasSuccessful: 1')" -ge 2 ]; }

[ "$(uname -s)" != Linux ] || command -v wine >/dev/null || fail "wine not found"

step "doctor"
g doctor

step "create (downloads the Windows server)"
g create starrupture smoke --port $port
[ -L "$inst/server/StarRupture/Saved/SaveGames" ] || fail "saves are not linked into the install"
[ -L "$inst/server/DSSettings.txt" ] || fail "the config file is not linked into the install"

step "start: the server creates a world"
g start smoke
wait_for 180 "the server to listen on UDP $port" udp_listening $port
wait_for 120 "the new world to run" world_runs "$inst"
if server_log "$inst" | grep "exist$\|exists"; then fail "the server refused to create the world"; fi
has StartNewGame true && has LoadSavedGame false || fail "the config doesn't ask for a new world"
for p in $port 30020; do ! tcp_open $p || fail "the remote management listens on TCP $p"; done
[ "$(wc -l < "$inst/logs/server.log")" -gt 10 ] || fail "gsm logs has no output from the server"
g stop smoke | tee "$work/stop.txt"
grep -q 'smoke: stopped' "$work/stop.txt" || fail "the server had to be killed"
[ ! -e "$save" ] || fail "the server saved without players: the guide says it doesn't"

step "make the first save, which takes a player or the remote management"
# Runs the installed server without gsm, on a port of its own, with the remote
# management that gsm keeps off. The save object is found through the start
# map, which is gone once the world runs.
rc() { curl -sS -m 5 -X PUT -H 'Content-Type: application/json' http://127.0.0.1:7799/remote/object/call -d "$1"; }
save_object() {
  saver=$(rc '{"objectPath":"/Script/Engine.Default__SubsystemBlueprintLibrary","functionName":"GetGameInstanceSubsystem","parameters":{"ContextObject":"/Game/Chimera/Maps/DedicatedServerStart.DedicatedServerStart:PersistentLevel.BP_DedicatedServerSettingsActor_C_1.DedicatedServerSettingsComp","Class":"/Script/Chimera.CrSaveSubsystem"}}' |
    grep -o '/[^"]*CrSaveSubsystem_[0-9]*')
}
exe="$inst/server/StarRupture/Binaries/Win64/StarRuptureServerEOS-Win64-Shipping.exe"
rm -f "$inst/server/StarRupture/Saved/Logs/StarRupture.log"
if $windows; then
  (cd "$inst/server" && exec "$exe" -Log -Port=7799) >"$work/rc.log" 2>&1 &
else
  (cd "$inst/server" && WINEPREFIX="$inst/wine" exec wine "$exe" -Log -Port=7799) >"$work/rc.log" 2>&1 &
fi
rc_pid=$!
wait_for 120 "the remote management" save_object
wait_for 120 "the world to run" world_runs "$inst"
sleep 5
rc "{\"objectPath\":\"$saver\",\"functionName\":\"SaveGame\"}"
wait_for 60 "the first save" test -s "$save"
sleep 2 # the .met file beside it
kill $rc_pid
wait $rc_pid || true
rc_pid=
wait_for 60 "that server to exit" eval '! udp_listening 7799'
rm -rf "$inst/saves/DefaultSession"
ls -l "$inst/saves/World"
want=$(world_hash)

step "start: the server loads the world"
g start smoke
wait_for 180 "the server to listen on UDP $port" udp_listening $port
wait_for 120 "the saved world to run" world_runs "$inst"
if server_log "$inst" | grep "exist$\|exists"; then fail "the server refused to load the world"; fi
has StartNewGame false && has LoadSavedGame true || fail "the config doesn't ask for the saved world"
[ -L "$inst/server/DSSettings.txt" ] || fail "the server replaced the config link with a file"

if $hold; then
  echo
  read -r -p "Server is up on UDP $port. Connect with a game client, then press Enter to continue... " _ || true
  want=
fi

step "stop"
g stop smoke | tee "$work/stop.txt"
grep -q 'smoke: stopped' "$work/stop.txt" || fail "the server had to be killed"
g status | grep 'smoke .* stopped' >/dev/null || fail "status doesn't show smoke stopped"
[ -z "$want" ] || [ "$(world_hash)" = "$want" ] || fail "the server changed the save while nobody played"
want=$(world_hash)
stop_id=$(g save list smoke | awk '$4 == "stop" {id = $1} END {print id}')
[ -n "$stop_id" ] || fail "no stop snapshot"
g config log smoke

step "restore $stop_id over a corrupted save"
echo corrupted > "$save"
g save restore smoke "$stop_id"
[ "$(world_hash)" = "$want" ] || fail "restored saves differ from the snapshot"

step "start again on the restored world"
g start smoke
wait_for 180 "the server to listen again" udp_listening $port
wait_for 120 "the restored world to run" world_runs "$inst"
if server_log "$inst" | grep "exist$\|exists"; then fail "the server refused to load the restored world"; fi

step "a second instance gets the next port and runs beside the first"
g create starrupture smoke2 --port $port | tail -n 2 | tee "$work/create2.txt"
grep -q "port $((port + 1))" "$work/create2.txt" || fail "smoke2 didn't get port $((port + 1))"
g start smoke2
wait_for 180 "smoke2 to listen on UDP $((port + 1))" udp_listening $((port + 1))
wait_for 120 "smoke2's world to run" world_runs "$home/instances/smoke2"
udp_listening $port || fail "smoke stopped listening when smoke2 started"
g status | grep -q "^smoke2 .* running" || fail "smoke2 is not running beside smoke"
g status | grep -q "^smoke .* running" || fail "smoke is not running beside smoke2"
g stop smoke smoke2

step "update (expect: already up to date)"
g update smoke
[ -L "$inst/server/StarRupture/Saved/SaveGames" ] || fail "saves link lost after update"
[ -L "$inst/server/DSSettings.txt" ] || fail "config link lost after update"

step "snapshots"
g save list smoke
