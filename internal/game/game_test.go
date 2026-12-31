package game

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRenderArgs(t *testing.T) {
	g := Game{Args: []string{"-port={port}", "-fixed", "{a}-{b}"}}
	got, err := g.RenderArgs(map[string]string{"port": "8211", "a": "x", "b": "y"})
	if err != nil || !slices.Equal(got, []string{"-port=8211", "-fixed", "x-y"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := g.RenderArgs(map[string]string{"port": "1"}); err == nil {
		t.Fatal("want error for missing placeholder values")
	}
}

func TestPalworld(t *testing.T) {
	g, err := Get("palworld")
	if err != nil {
		t.Fatal(err)
	}
	if g.Supports("darwin") || !g.Supports("linux") || !g.Supports("windows") {
		t.Fatalf("platforms: %v", g.Platforms())
	}
	if !slices.Equal(g.Placeholders(), []string{"port", "players"}) {
		t.Fatalf("placeholders: %v", g.Placeholders())
	}
	if _, err := Get("nope"); err == nil {
		t.Fatal("want error for unknown game")
	}
}

func TestSetKeysLeaveOutPort(t *testing.T) {
	if got := Palworld.SetKeys(); !slices.Equal(got, []string{"players"}) {
		t.Fatalf("SetKeys = %v, want [players]", got)
	}
}

var (
	validName  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	validAppID = regexp.MustCompile(`^[1-9][0-9]*$`)
	platforms  = []string{"linux", "windows", "darwin"} // the release targets
)

// relPath checks an install-relative path: "/"-separated, not absolute, no
// "..", and nothing Windows reads as a drive or stream (":").
func relPath(what, p string) error {
	if !fs.ValidPath(p) || p == "." || strings.ContainsAny(p, `\:`) {
		return fmt.Errorf("%s %q must be a relative path inside the install, using /", what, p)
	}
	return nil
}

// within reports whether p is dir or inside it.
func within(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// validate checks a game definition for mistakes that would otherwise only
// show when someone runs that game.
func validate(g Game) error {
	if !validName.MatchString(g.Name) || g.Title == "" {
		return fmt.Errorf("bad name %q or empty title", g.Name)
	}
	if !validAppID.MatchString(g.SteamAppID) {
		return fmt.Errorf("steam app ID %q is not a positive number", g.SteamAppID)
	}
	if len(g.Launch) == 0 {
		return errors.New("no platform")
	}
	keys := g.Placeholders()
	for _, goos := range g.Platforms() {
		l := g.Launch[goos]
		if !slices.Contains(platforms, goos) {
			return fmt.Errorf("unknown platform %q", goos)
		}
		if (l.ConfigDir == "") == (l.ConfigFile == "") {
			return fmt.Errorf("%s needs a config dir or a config file, not both", goos)
		}
		config, what := l.ConfigDir, "config dir"
		if l.ConfigFile != "" {
			config, what = l.ConfigFile, "config file"
		}
		for _, p := range [][2]string{{"command", l.Command}, {what, config}, {"saves dir", l.SavesDir}} {
			if err := relPath(goos+" "+p[0], p[1]); err != nil {
				return err
			}
		}
		// Both are replaced by links to user data, so they must not overlap,
		// unless the saves are in the server's home folder, not the install.
		if !l.HomeSaves && (within(config, l.SavesDir) || within(l.SavesDir, config)) {
			return fmt.Errorf("%s %s %q and saves dir %q overlap", goos, what, config, l.SavesDir)
		}
		if g.DefaultConfig != "" && (within(g.DefaultConfig, config) || !l.HomeSaves && within(g.DefaultConfig, l.SavesDir)) {
			return fmt.Errorf("default config %q is inside a path that gets linked to user data", g.DefaultConfig)
		}
		if l.Wine && g.StopSignal == 0 {
			return fmt.Errorf("%s: a Wine launch needs a stop signal: SIGTERM kills Wine without letting the server save", goos)
		}
		if l.Wine && l.HomeSaves {
			return fmt.Errorf("%s: Wine ignores the home folder gsm sets, so instances would share saves", goos)
		}
		if l.Wine && goos == "windows" {
			return errors.New("windows runs Windows servers natively, not through Wine")
		}
		names := map[string]bool{path.Base(l.ConfigFile): true}
		for _, f := range l.LinkFiles {
			if err := relPath(goos+" link file", f); err != nil {
				return err
			}
			if !l.HomeSaves && within(f, l.SavesDir) || l.ConfigDir != "" && within(f, l.ConfigDir) {
				return fmt.Errorf("%s link file %q is inside a path that gets linked to user data", goos, f)
			}
			if n := path.Base(f); names[n] {
				return fmt.Errorf("%s: two files would be config/%s", goos, n)
			} else {
				names[n] = true
			}
		}
		if g.World != nil && l.ConfigFile == "" {
			return fmt.Errorf("%s has world keys but no config file", goos)
		}
		if g.DefaultConfig != "" && l.ConfigFile != "" {
			return fmt.Errorf("%s: a default config can only seed a config dir; a config file is created by gsm or the server", goos)
		}
		if g.StopWait(goos) <= 0 {
			return fmt.Errorf("%s: stop timeout must be positive", goos)
		}
		if g.ConfigPortKey != "" && l.ConfigFile == "" {
			return fmt.Errorf("%s has a config port key but no config file", goos)
		}
		// Otherwise every instance would get the game's built-in port.
		if !slices.Contains(keys, "port") && g.ConfigPortKey == "" {
			return fmt.Errorf("%s: the port reaches the server neither through {port} nor a config port key", goos)
		}
	}
	if g.DefaultConfig != "" && g.ConfigText != "" {
		return errors.New("a default config and a config text would be the same file")
	}
	if g.ConfigText != "" && g.DefaultConfigName == "" {
		for _, goos := range g.Platforms() {
			if g.Launch[goos].ConfigDir != "" {
				return fmt.Errorf("%s: a config text for a config dir needs a file name", goos)
			}
		}
	}
	if g.DefaultConfigName != "" {
		if n := g.DefaultConfigName; !fs.ValidPath(n) || n == "." || strings.ContainsAny(n, `/\:`) {
			return fmt.Errorf("default config name %q must be a file name", n)
		}
	}
	if g.DefaultConfig != "" {
		if err := relPath("default config", g.DefaultConfig); err != nil {
			return err
		}
	}
	if g.World != nil {
		// gsm reads these from the file on the first start, so its text must have them.
		var cfg map[string]string
		if err := json.Unmarshal([]byte(g.ConfigText), &cfg); err != nil {
			return fmt.Errorf("world keys need a config text of JSON strings: %v", err)
		}
		for _, k := range []string{g.World.New, g.World.Load, g.World.Session, g.World.Save} {
			if cfg[k] == "" {
				return fmt.Errorf("config text has no world key %q", k)
			}
		}
		if n := g.World.SaveFile; relPath("save file", n) != nil || path.Base(n) != n || cfg[g.World.Save] != n {
			return fmt.Errorf("world save file %q must be a file name, and the one in the config text", n)
		}
	}
	if g.DefaultPort < 1 || g.DefaultPort > 65535 {
		return fmt.Errorf("default port %d out of range", g.DefaultPort)
	}
	for k, off := range g.ExtraPorts {
		if !slices.Contains(keys, k) || k == "port" {
			return fmt.Errorf("extra port %q is not a placeholder in args", k)
		}
		if _, ok := g.Defaults[k]; ok {
			return fmt.Errorf("extra port %q has a default too", k)
		}
		if p := g.DefaultPort + off; off == 0 || p < 1 || p > 65535 {
			return fmt.Errorf("extra port %q at %+d from the port is out of range or the port itself", k, off)
		}
	}
	for _, a := range g.Args {
		// A brace left after removing valid placeholders is one RenderArgs would pass through.
		if strings.ContainsAny(placeholder.ReplaceAllString(a, ""), "{}") {
			return fmt.Errorf("arg %q has a malformed placeholder", a)
		}
	}
	for _, k := range keys {
		_, extra := g.ExtraPorts[k]
		if _, ok := g.Defaults[k]; !ok && !extra && k != "port" {
			return fmt.Errorf("placeholder {%s} has no default", k)
		}
	}
	for k := range g.Defaults {
		if !slices.Contains(keys, k) || k == "port" {
			return fmt.Errorf("default %q is not a placeholder in args (port comes from the instance)", k)
		}
	}
	return nil
}

func TestBuiltinGamesAreValid(t *testing.T) {
	seen := map[string]bool{}
	for _, g := range All() {
		if err := validate(g); err != nil {
			t.Errorf("%s: %v", g.Name, err)
		}
		if seen[g.Name] {
			t.Errorf("%s: defined twice", g.Name)
		}
		seen[g.Name] = true
	}
}

func TestValidateCatchesMistakes(t *testing.T) {
	launch := func(goos string, l Launch) func(*Game) {
		return func(g *Game) { g.Launch = map[string]Launch{goos: l} }
	}
	// Each case breaks Palworld one way and names the error it must cause.
	for _, c := range []struct {
		want    string
		breakIt func(*Game)
	}{
		{"must be a relative path", launch("linux", Launch{Command: "../x.sh", ConfigDir: "c", SavesDir: "s"})},
		{"must be a relative path", launch("linux", Launch{Command: "/bin/x", ConfigDir: "c", SavesDir: "s"})},
		{"must be a relative path", launch("windows", Launch{Command: `a\x.exe`, ConfigDir: "c", SavesDir: "s"})},
		{"must be a relative path", launch("windows", Launch{Command: "C:/x.exe", ConfigDir: "c", SavesDir: "s"})},
		{"must be a relative path", launch("linux", Launch{Command: "x", ConfigDir: "c"})},
		{"overlap", launch("linux", Launch{Command: "x", ConfigDir: "Saved", SavesDir: "Saved/SaveGames"})},
		{"overlap", launch("linux", Launch{Command: "x", ConfigDir: "d", SavesDir: "d"})},
		{"unknown platform", launch("plan9", Launch{Command: "x", ConfigDir: "c", SavesDir: "s"})},
		{"no platform", func(g *Game) { g.Launch = nil }},
		{"has no default", func(g *Game) { g.Args = append(slices.Clone(g.Args), "-x={typo}") }},
		{"malformed", func(g *Game) { g.Args = append(slices.Clone(g.Args), "-x={Players}") }},
		{"not a placeholder", func(g *Game) { g.Defaults = map[string]string{"players": "4", "playres": "4"} }},
		{"not a placeholder", func(g *Game) { g.Defaults = map[string]string{"players": "4", "port": "1"} }},
		{"out of range", func(g *Game) { g.DefaultPort = 70000 }},
		{"stop timeout", func(g *Game) { g.StopTimeout = 0 }},
		{"must be a relative path", func(g *Game) { g.DefaultConfig = "../x.ini" }},
		{"linked to user data", func(g *Game) { g.DefaultConfig = "Pal/Saved/Config/LinuxServer/x.ini" }},
		{"not both", launch("linux", Launch{Command: "x", ConfigDir: "c", ConfigFile: "c.json", SavesDir: "s"})},
		{"not both", launch("linux", Launch{Command: "x", SavesDir: "s"})},
		{"must be a relative path", launch("linux", Launch{Command: "x", ConfigFile: "../c.json", SavesDir: "s"})},
		{"overlap", launch("linux", Launch{Command: "x", ConfigFile: "s/c.json", SavesDir: "s"})},
		{"no config file", func(g *Game) { g.ConfigPortKey = "queryPort" }},
		{"natively", func(g *Game) {
			g.StopSignal = syscall.SIGINT
			g.Launch = map[string]Launch{"windows": {Command: "x.exe", ConfigDir: "c", SavesDir: "s", Wine: true}}
		}},
		{"would share saves", func(g *Game) {
			g.StopSignal = syscall.SIGINT
			g.Launch = map[string]Launch{"linux": {Command: "x.exe", ConfigDir: "c", SavesDir: "s", Wine: true, HomeSaves: true}}
		}},
		{`extra port "x" is not a placeholder`, func(g *Game) { g.ExtraPorts = map[string]int{"x": 1} }},
		{"has a default too", func(g *Game) { g.ExtraPorts = map[string]int{"players": 1} }},
		{"or the port itself", func(g *Game) { g.Args, g.ExtraPorts = append(slices.Clone(g.Args), "{x}"), map[string]int{"x": 0} }},
		{"out of range", func(g *Game) { g.Args, g.ExtraPorts = append(slices.Clone(g.Args), "{x}"), map[string]int{"x": 60000} }},
		{"needs a stop signal", launch("linux", Launch{Command: "x.exe", ConfigDir: "c", SavesDir: "s", Wine: true})},
		{"only seed a config dir", launch("linux", Launch{Command: "x", ConfigFile: "c.json", SavesDir: "s"})},
		{"neither through {port}", func(g *Game) { g.Args = []string{"-players={players}"} }},
		{"must be a file name", func(g *Game) { g.DefaultConfigName = "a/b.ini" }},
		{"must be a file name", func(g *Game) { g.DefaultConfigName = ".." }},
		{"must be a relative path", launch("linux", Launch{Command: "x", ConfigFile: "c.json", LinkFiles: []string{"../p"}, SavesDir: "s"})},
		{"linked to user data", launch("linux", Launch{Command: "x", ConfigFile: "c.json", LinkFiles: []string{"s/p"}, SavesDir: "s"})},
		{"two files would be", launch("linux", Launch{Command: "x", ConfigFile: "c.json", LinkFiles: []string{"a/c.json"}, SavesDir: "s"})},
		{"but no config file", func(g *Game) { g.World = StarRupture.World }},
		{"would be the same file", func(g *Game) { g.ConfigText = "x" }},
		{"needs a file name", func(g *Game) { g.DefaultConfig, g.DefaultConfigName, g.ConfigText = "", "", "x" }},
		{"no world key", func(g *Game) {
			*g = StarRupture
			g.World = &WorldKeys{New: "nope", Load: "LoadSavedGame", Session: "SessionName", Save: "SaveGameName"}
		}},
		{"must be a file name, and", func(g *Game) {
			*g = StarRupture
			w := *g.World
			w.SaveFile = "Other.sav"
			g.World = &w
		}},
		{"of JSON strings", func(g *Game) { *g = StarRupture; g.ConfigText = "" }},
		{"positive number", func(g *Game) { g.SteamAppID = "-5" }},
		{"bad name", func(g *Game) { g.Name = "Pal World" }},
	} {
		g := Palworld
		c.breakIt(&g)
		if err := validate(g); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want error containing %q, got %v", c.want, err)
		}
	}
}

// A game configured by one JSON file, with the port in it and no args.
func TestValidateAcceptsConfigFileGame(t *testing.T) {
	g := Game{
		Name: "filegame", Title: "File Game", SteamAppID: "1",
		Launch:        map[string]Launch{"linux": {Command: "srv", ConfigFile: "srv.json", SavesDir: "savegame"}},
		ConfigPortKey: "queryPort", DefaultPort: 15637, StopTimeout: time.Second,
	}
	if err := validate(g); err != nil {
		t.Fatal(err)
	}
}

func TestEnshrouded(t *testing.T) {
	g, err := Get("enshrouded")
	if err != nil {
		t.Fatal(err)
	}
	if g.Supports("darwin") || !g.Launch["linux"].Wine || g.Launch["windows"].Wine {
		t.Fatalf("launch: %+v", g.Launch)
	}
	l, w := g.Launch["linux"], g.Launch["windows"]
	if l.Command != "enshrouded_server.exe" || l.ConfigFile != "enshrouded_server.json" || l.SavesDir != "savegame" ||
		w.Command != l.Command || w.ConfigFile != l.ConfigFile || w.SavesDir != l.SavesDir || g.ConfigPortKey != "queryPort" {
		t.Fatalf("paths: %+v, port key %q", g.Launch, g.ConfigPortKey)
	}
	if g.InstallPlatform("linux") != "windows" || g.InstallPlatform("windows") != "" {
		t.Fatal("install platform")
	}
	if g.Signal() != syscall.SIGINT {
		t.Fatalf("stop signal %v", g.Signal())
	}
	if args, err := g.RenderArgs(map[string]string{"port": "15637"}); err != nil || len(args) != 0 {
		t.Fatalf("args %v, %v", args, err)
	}
}

func TestSatisfactory(t *testing.T) {
	g, err := Get("satisfactory")
	if err != nil {
		t.Fatal(err)
	}
	if g.Supports("darwin") || !g.Launch["linux"].HomeSaves || !g.Launch["windows"].HomeSaves || g.InstallPlatform("linux") != "" {
		t.Fatalf("launch: %+v", g.Launch)
	}
	if l, w := g.StopWait("linux"), g.StopWait("windows"); l != 60*time.Second || w != 10*time.Second {
		t.Fatalf("stop waits %s on Linux, %s on Windows", l, w)
	}
	if got := g.Ports(7777); !slices.Equal(got, []int{7777, 8888}) {
		t.Fatalf("ports %v", got)
	}
	if got := g.SetKeys(); !slices.Equal(got, []string{"players"}) {
		t.Fatalf("SetKeys = %v, want [players]: the reliable port follows the port", got)
	}
}

func TestStarRupture(t *testing.T) {
	g, err := Get("starrupture")
	if err != nil {
		t.Fatal(err)
	}
	if g.Supports("darwin") || !g.Launch["linux"].Wine || g.Launch["windows"].Wine || g.InstallPlatform("linux") != "windows" {
		t.Fatalf("launch: %+v", g.Launch)
	}
	// The remote management has no password, so it must stay off.
	args, err := g.RenderArgs(map[string]string{"port": "7778"})
	if err != nil || !slices.Equal(args, []string{"-Log", "-Port=7778", "-RCWebControlDisable", "-RCWebInterfaceDisable"}) {
		t.Fatalf("args %v, %v", args, err)
	}
}
