// Package game holds the built-in game definitions. They are compile-time Go
// values: adding a game means adding a value here and rebuilding.
package game

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Launch is how to start the server on one OS. Paths are relative to the
// install directory and use "/".
type Launch struct {
	Command   string
	ConfigDir string // where the server reads its config
	// ConfigFile is a single config file the server reads, for servers that
	// keep their config in one file instead of a folder. A launch has
	// ConfigDir or ConfigFile, not both.
	ConfigFile string
	// LinkFiles are further files the server reads or writes in the install,
	// such as password files. Each is linked to a file of its name in config/.
	LinkFiles []string
	SavesDir  string // where the server writes its saves
	// HomeSaves makes SavesDir relative to the home folder of the user running
	// the server, for servers that save there. gsm gives each instance a home
	// folder of its own, so instances don't share saves.
	HomeSaves bool
	// Wine runs Command, a Windows server, through Wine, and installs the
	// game's Windows build. For games without a server for this OS.
	Wine bool
	// StopTimeout replaces the game's on this OS; zero keeps the game's.
	StopTimeout time.Duration
}

// WorldKeys are the top-level JSON keys of a server that must be told whether
// to create its world or load the saved one, which is
// <SavesDir>/<value of Session>/<SaveFile>. All values are strings. Before
// each start gsm sets New and Load to "true" or "false", and Save to SaveFile,
// the only file the server saves to: with another name there, every start
// would load that file and drop what was saved since.
type WorldKeys struct {
	New, Load, Session, Save string
	SaveFile                 string
}

type Game struct {
	Name        string
	Title       string
	SteamAppID  string
	Launch      map[string]Launch // keyed by GOOS
	Args        []string          // each element may contain {placeholders}
	DefaultPort int
	// ExtraPorts are the further ports the server listens on, as offsets from
	// the instance's port, keyed by the Args placeholder that passes each one.
	ExtraPorts  map[string]int
	Defaults    map[string]string // default values for Args placeholders
	StopTimeout time.Duration
	// StopSignal asks the server to shut down; zero means SIGTERM. Windows
	// always gets Ctrl+Break.
	StopSignal syscall.Signal
	// ConfigPortKey is the top-level JSON key in a Launch.ConfigFile that
	// holds the port; gsm sets it to the instance's port before each start.
	ConfigPortKey string
	// ConfigText is written to a missing Launch.ConfigFile, or with a
	// Launch.ConfigDir to a missing DefaultConfigName in it, for servers that
	// don't create the file or whose defaults gsm changes. Empty means none.
	ConfigText string
	// World names the keys in a Launch.ConfigFile that tell the server which
	// world to run; nil for servers that find their world themselves.
	World *WorldKeys
	// DefaultConfig is a file in the install copied into config/ on create,
	// so users have something to edit. Empty means none.
	DefaultConfig     string
	DefaultConfigName string
}

// Supports reports whether the game ships a server for goos.
func (g Game) Supports(goos string) bool {
	_, ok := g.Launch[goos]
	return ok
}

func (g Game) Platforms() []string {
	ps := make([]string, 0, len(g.Launch))
	for p := range g.Launch {
		ps = append(ps, p)
	}
	sort.Strings(ps)
	return ps
}

var placeholder = regexp.MustCompile(`\{([a-z_]+)\}`)

// RenderArgs fills {placeholders} in g.Args from vals. An unknown
// placeholder is an error, so a typo never reaches the server silently.
func (g Game) RenderArgs(vals map[string]string) ([]string, error) {
	out := make([]string, 0, len(g.Args))
	for _, a := range g.Args {
		var missing []string
		r := placeholder.ReplaceAllStringFunc(a, func(m string) string {
			k := m[1 : len(m)-1]
			v, ok := vals[k]
			if !ok {
				missing = append(missing, k)
			}
			return v
		})
		if len(missing) > 0 {
			return nil, fmt.Errorf("no value for {%s} in %q", strings.Join(missing, "}, {"), a)
		}
		out = append(out, r)
	}
	return out, nil
}

// Placeholders lists the args template's placeholder names, port included.
func (g Game) Placeholders() []string {
	var ks []string
	for _, a := range g.Args {
		for _, m := range placeholder.FindAllStringSubmatch(a, -1) {
			if !slices.Contains(ks, m[1]) {
				ks = append(ks, m[1])
			}
		}
	}
	return ks
}

// SetKeys lists the names usable with create --set: every placeholder except
// port, which has its own flag, and the extra ports, which follow from it.
func (g Game) SetKeys() []string {
	var ks []string
	for _, k := range g.Placeholders() {
		if _, extra := g.ExtraPorts[k]; k != "port" && !extra {
			ks = append(ks, k)
		}
	}
	return ks
}

// Ports lists every port a server on port listens on: port, then the extra
// ports in ascending order.
func (g Game) Ports(port int) []int {
	ps := []int{port}
	for _, off := range g.ExtraPorts {
		ps = append(ps, port+off)
	}
	slices.Sort(ps[1:])
	return ps
}

var Palworld = Game{
	Name:       "palworld",
	Title:      "Palworld",
	SteamAppID: "2394010",
	Launch: map[string]Launch{
		"linux": {Command: "PalServer.sh", ConfigDir: "Pal/Saved/Config/LinuxServer", SavesDir: "Pal/Saved/SaveGames"},
		// The server exe itself: PalServer.exe, a launcher, doesn't start it everywhere (not on a
		// headless Windows Server, seen in CI), and gsm then tracks the server directly.
		"windows": {Command: "Pal/Binaries/Win64/PalServer-Win64-Shipping-Cmd.exe", ConfigDir: "Pal/Saved/Config/WindowsServer", SavesDir: "Pal/Saved/SaveGames"},
	},
	Args:              []string{"-port={port}", "-players={players}", "-useperfthreads", "-NoAsyncLoadingThread", "-UseMultithreadForDS"},
	DefaultPort:       8211,
	Defaults:          map[string]string{"players": "16"},
	StopTimeout:       30 * time.Second,
	DefaultConfig:     "DefaultPalWorldSettings.ini",
	DefaultConfigName: "PalWorldSettings.ini",
}

// Enshrouded ships only a Windows server; on Linux it runs through Wine.
// Its whole config is one JSON file the server creates on first start, with
// the port in queryPort. Under Wine, SIGTERM kills it without saving;
// SIGINT shuts it down cleanly and saves.
var Enshrouded = Game{
	Name:       "enshrouded",
	Title:      "Enshrouded",
	SteamAppID: "2278520",
	Launch: map[string]Launch{
		"linux":   {Command: "enshrouded_server.exe", ConfigFile: "enshrouded_server.json", SavesDir: "savegame", Wine: true},
		"windows": {Command: "enshrouded_server.exe", ConfigFile: "enshrouded_server.json", SavesDir: "savegame"},
	},
	DefaultPort:   15637,
	ConfigPortKey: "queryPort",
	StopTimeout:   30 * time.Second,
	StopSignal:    syscall.SIGINT,
}

// Satisfactory saves in the user's home folder, not in the install, and needs
// a second port for its reliable messages, which must be free or it doesn't
// start. On Linux it exits cleanly on SIGINT, after 15 s while a world loads;
// on Windows it hangs on the way out and has to be killed. It saves on neither.
var Satisfactory = Game{
	Name:       "satisfactory",
	Title:      "Satisfactory",
	SteamAppID: "1690800",
	Launch: map[string]Launch{
		"linux": {Command: "FactoryServer.sh", ConfigDir: "FactoryGame/Saved/Config/LinuxServer", SavesDir: ".config/Epic/FactoryGame/Saved/SaveGames", HomeSaves: true},
		// The server itself, not the FactoryServer.exe launcher, as for Palworld.
		"windows": {Command: "Engine/Binaries/Win64/FactoryServer-Win64-Shipping-Cmd.exe", ConfigDir: "FactoryGame/Saved/Config/WindowsServer", SavesDir: "AppData/Local/FactoryGame/Saved/SaveGames", HomeSaves: true,
			// Ctrl+Break ends all but one of its threads within 2 s, and that one spins forever.
			StopTimeout: 10 * time.Second},
	},
	// FactoryGame names the project for the Windows exe; FactoryServer.sh adds
	// it too, and the server accepts it twice. The player limit goes on the
	// command line because the server deletes config/Game.ini when it exits.
	Args: []string{"FactoryGame", "-Port={port}", "-ReliablePort={reliable_port}",
		"-ini:Game:[/Script/Engine.GameSession]:MaxPlayers={players}", "-log", "-unattended"},
	DefaultPort: 7777,
	ExtraPorts:  map[string]int{"reliable_port": 1111}, // 8888, its default
	Defaults:    map[string]string{"players": "4"},
	// The server adds its other settings to this file. It autosaves every
	// 300 s by default; a stop loses what came after the last save.
	ConfigText: `[/Script/FactoryGame.FGGameUserSettings]
mFloatValues=(("FG.AutosaveInterval", 120.000000))
`,
	DefaultConfigName: "GameUserSettings.ini",
	StopTimeout:       60 * time.Second,
	StopSignal:        syscall.SIGINT,
}

// StarRupture ships only a Windows server; on Linux it runs through Wine. It
// never creates its config file, and without one it waits in a lobby with no
// world. It exits on SIGINT without saving. The two -RC arguments turn off its
// remote management, which would listen on every interface and let anyone who
// reaches it save or replace the world without a password.
var StarRupture = Game{
	Name:       "starrupture",
	Title:      "StarRupture",
	SteamAppID: "3809400",
	Launch: map[string]Launch{
		"linux":   starRuptureLaunch(true),
		"windows": starRuptureLaunch(false),
	},
	Args:        []string{"-Log", "-Port={port}", "-RCWebControlDisable", "-RCWebInterfaceDisable"},
	DefaultPort: 7777,
	ConfigText: `{
  "SessionName": "World",
  "SaveGameInterval": "120",
  "StartNewGame": "true",
  "LoadSavedGame": "false",
  "SaveGameName": "AutoSave0.sav"
}
`,
	World:       &WorldKeys{New: "StartNewGame", Load: "LoadSavedGame", Session: "SessionName", Save: "SaveGameName", SaveFile: "AutoSave0.sav"},
	StopTimeout: 30 * time.Second,
	StopSignal:  syscall.SIGINT,
}

func starRuptureLaunch(wine bool) Launch {
	return Launch{
		// The server itself, not the StarRuptureServerEOS.exe launcher, as for Palworld.
		Command:    "StarRupture/Binaries/Win64/StarRuptureServerEOS-Win64-Shipping.exe",
		ConfigFile: "DSSettings.txt",
		LinkFiles:  []string{"Password.json", "PlayerPassword.json"},
		SavesDir:   "StarRupture/Saved/SaveGames",
		Wine:       wine,
	}
}

var all = []Game{Palworld, Enshrouded, Satisfactory, StarRupture}

func All() []Game { return all }

func Get(name string) (Game, error) {
	for _, g := range all {
		if g.Name == name {
			return g, nil
		}
	}
	return Game{}, fmt.Errorf("unknown game %q (see: gsm game list)", name)
}

// Signal is the signal that asks the server to shut down.
func (g Game) Signal() syscall.Signal {
	if g.StopSignal == 0 {
		return syscall.SIGTERM
	}
	return g.StopSignal
}

// StopWait is how long the server on goos gets to shut down before it is killed.
func (g Game) StopWait(goos string) time.Duration {
	if t := g.Launch[goos].StopTimeout; t != 0 {
		return t
	}
	return g.StopTimeout
}

// InstallPlatform is the steamcmd platform to force on goos: Windows for a
// Wine launch, otherwise none (the host's).
func (g Game) InstallPlatform(goos string) string {
	if g.Launch[goos].Wine {
		return "windows"
	}
	return ""
}
