#!/usr/bin/env bash
# Smoke test against the real Satisfactory dedicated server: the full gsm
# lifecycle with a real steamcmd download (about 3 GB per instance on Linux,
# 15 GB on Windows, two instances) in a throwaway home, deleted at the end,
# also on failure. Run it before a release:
#
#   nix develop -c scripts/smoke-satisfactory.sh [--hold]
#
# --hold pauses while the server runs, so you can connect with a game client
# (admin password: smoke). Needs steamcmd (and steam-run plus steamclient.so
# on NixOS), git, curl, ss (on Linux) and free ports 7787, 7788, 8898 and
# 8899, not the defaults, so the test shows the server takes both port
# arguments. Also runs on Windows (Git Bash); see
# .github/workflows/smoke-windows.yml.
server_procs='*Factory*'
port=7787
. "$(dirname "$0")/smoke-lib.sh"
inst="$home/instances/smoke"
worlds="$inst/saves/server"

# api <port> <function> [json data]: one call to the server's HTTPS API, which
# has a self-signed certificate. $token authorizes it once set.
token=
api() {
  curl -ksS -m 60 -X POST -H 'Content-Type: application/json' ${token:+-H "Authorization: Bearer $token"} \
    "https://127.0.0.1:$1/api/v1" -d "{\"function\":\"$2\",\"data\":${3:-{\}}}"
}
api_up() { api "$1" HealthCheck '{"ClientCustomData":""}' | grep -q healthy; }
game_running() { api "$port" QueryServerState | grep -q '"isGameRunning":true'; }
login() { sed -n 's/.*"authenticationToken":"\([^"]*\)".*/\1/p'; }
tcp_open() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }
has_world() { [ -n "$(find "$worlds" -name '*.sav' -print -quit)" ]; }
world_hash() { (cd "$inst/saves" && find . -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1); }

# The user's own Satisfactory folder, which gsm must never write to.
if $windows; then own="$LOCALAPPDATA/FactoryGame"; else own="$HOME/.config/Epic/FactoryGame"; fi
own_files() { find "$own" -type f -printf '%p %s %T@\n' 2>/dev/null | sort || true; }
own_before=$(own_files)

step "doctor"
g doctor

step "create (downloads the server)"
g create satisfactory smoke --port $port --set players=6

step "start"
g start smoke
wait_for 180 "the server's API on TCP $port" api_up $port
udp_listening $port || fail "nothing listens on UDP $port"
tcp_open 8898 || fail "the reliable port, TCP 8898, isn't open"
[ -f "$inst/saves/ServerSettings.$port.sav" ] || fail "the server settings are not in the instance's saves"

step "claim the server and create a world through its API"
token=$(api $port PasswordlessLogin '{"MinimumPrivilegeLevel":"InitialAdmin"}' | login)
[ -n "$token" ] || fail "no login token from an unclaimed server"
token=$(api $port ClaimServer '{"ServerName":"smoke","AdminPassword":"smoke"}' | login)
[ -n "$token" ] || fail "couldn't claim the server"
api $port CreateNewGame '{"NewGameData":{"SessionName":"smoke","MapName":"","StartingLocation":"","bSkipOnboarding":true,"AdvancedGameSettings":{},"CustomOptionsOnlyForModding":{},"GameModeSettings":{}}}'
wait_for 180 "the world to run" game_running
api $port SaveGame '{"SaveName":"manual"}'
wait_for 60 "a world save in the instance's saves" has_world
api $port QueryServerState | grep -q '"playerLimit":6' || fail "the player limit isn't 6"
api $port GetServerOptions | grep -q '"FG.AutosaveInterval":"120' || fail "the server doesn't autosave every 120 s"
ls -l "$worlds"

if $hold; then
  echo
  read -r -p "Server is up on port $port. Connect with a game client, then press Enter to continue... " _ || true
fi

step "snapshot while running (expect a save-flush warning)"
# The server may rewrite a save mid-snapshot; gsm then says "try again".
for try in 1 2 3; do g save snapshot smoke -m "smoke: running" && break; [ $try = 3 ] && fail "live snapshot failed 3 times"; sleep 2; done

step "stop"
g stop smoke | tee "$work/stop.txt"
# On Windows it hangs in its own exit, so gsm kills it; the start below shows the world survives that.
$windows || grep -q 'smoke: stopped' "$work/stop.txt" || fail "the server had to be killed"
g status | grep 'smoke .* stopped' >/dev/null || fail "status doesn't show smoke stopped"
grep -q 'FG.AutosaveInterval", 120' "$inst/config/GameUserSettings.ini" || fail "the server dropped the autosave interval from its config"
[ -f "$inst/config/Engine.ini" ] || fail "the server wrote no config into config/"
stop_id=$(g save list smoke | awk '$4 == "stop" {id = $1} END {print id}')
[ -n "$stop_id" ] || fail "no stop snapshot"
want=$(world_hash)

step "restore $stop_id over a corrupted save"
for f in "$worlds"/*.sav; do echo corrupted > "$f"; done
g save restore smoke "$stop_id"
[ "$(world_hash)" = "$want" ] || fail "restored saves differ from the snapshot"

step "start again on the restored world, without its home folder"
rm -rf "$inst/home" # disposable: only a link to saves/ and caches
g start smoke
wait_for 180 "the API again" api_up $port
token=$(api $port PasswordLogin '{"MinimumPrivilegeLevel":"Administrator","Password":"smoke"}' | login)
[ -n "$token" ] || fail "the restored server lost its admin password"
wait_for 180 "the restored world to run" game_running
api $port QueryServerState | grep -q '"activeSessionName":"smoke"' || fail "the server didn't load the restored world"

step "a second instance runs beside the first, with its own ports and saves"
g create satisfactory smoke2 --port $port | tail -n 2 | tee "$work/create2.txt"
grep -q '7788 and 8899' "$work/create2.txt" || fail "smoke2 didn't get ports 7788 and 8899"
g start smoke2
token=
wait_for 180 "smoke2's API on TCP 7788" api_up 7788
tcp_open 8899 || fail "smoke2's reliable port, TCP 8899, isn't open"
api_up $port || fail "smoke's API is gone since smoke2 started"
[ -f "$home/instances/smoke2/saves/ServerSettings.7788.sav" ] || fail "smoke2's settings are not in its own saves"
[ ! -e "$home/instances/smoke2/saves/server/manual.sav" ] || fail "smoke2 shares smoke's worlds"
[ ! -e "$inst/saves/ServerSettings.7788.sav" ] || fail "smoke2 wrote into smoke's saves"
g stop smoke smoke2

step "update (expect: already up to date)"
g update smoke
has_world || fail "the worlds are gone after update"
[ "$(own_files)" = "$own_before" ] || fail "the server wrote into the user's own folder $own"

step "snapshots"
g save list smoke
