package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/chopsticks-user/gsm/internal/game"
	"github.com/chopsticks-user/gsm/internal/instance"
)

// game show must not list port among the --set keys: create rejects
// --set port=... and wants --port.
func TestSettingsLineKeepsPortOutOfSet(t *testing.T) {
	if got, want := settingsLine(game.Palworld), "players (set with --set k=v); port with --port"; got != want {
		t.Fatalf("settingsLine(palworld) = %q, want %q", got, want)
	}
	onlyPort := game.Game{Args: []string{"-port={port}"}}
	if got, want := settingsLine(onlyPort), "none; port with --port"; got != want {
		t.Fatalf("settingsLine(port only) = %q, want %q", got, want)
	}
}

// A game with one JSON config file in the install: linkData links it to
// config/<file> and keeps its port key equal to the instance's port.
func TestLinkDataConfigFile(t *testing.T) {
	g := game.Game{
		Launch:        map[string]game.Launch{runtime.GOOS: {Command: "srv", ConfigFile: "srv.json", SavesDir: "savegame"}},
		ConfigPortKey: "queryPort",
	}
	inst := instance.Instance{Name: "main", Dir: t.TempDir(), Config: instance.Config{Port: 15637}}
	cfg := filepath.Join(inst.ConfigDir(), "srv.json")
	readCfg := func() string {
		t.Helper()
		b, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if err := linkData(inst, g); err != nil {
		t.Fatal(err)
	}
	if dest, err := os.Readlink(filepath.Join(inst.ServerDir(), "srv.json")); err != nil || dest != cfg {
		t.Fatalf("link -> %q, %v", dest, err)
	}
	if got := readCfg(); got != "{\n  \"queryPort\": 15637\n}\n" {
		t.Fatalf("fresh config %q", got)
	}
	// The server fills in the file; a hand edit changes the port. The next
	// link puts the instance's port back and leaves the rest alone.
	if err := os.WriteFile(cfg, []byte("{\n  \"name\": \"x\",\n  \"queryPort\": 1\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inst.Port = 15638
	if err := linkData(inst, g); err != nil {
		t.Fatal(err)
	}
	if got := readCfg(); got != "{\n  \"name\": \"x\",\n  \"queryPort\": 15638\n}\n" {
		t.Fatalf("relinked config %q", got)
	}
	// An invalid file fails and stays untouched.
	if err := os.WriteFile(cfg, []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := linkData(inst, g); err == nil || readCfg() != "{oops" {
		t.Fatalf("invalid config: err %v, content %q", err, readCfg())
	}
}

// A Wine launch runs "wine <exe> <args>", never through steam-run; other
// launches keep going through steam-run on NixOS.
func TestLaunchCommand(t *testing.T) {
	for _, c := range []struct {
		wine, nixos bool
		name        string
		args        []string
	}{
		{true, true, "wine", []string{"/s/srv.exe", "-a"}},
		{true, false, "wine", []string{"/s/srv.exe", "-a"}},
		{false, true, "steam-run", []string{"/s/srv.exe", "-a"}},
		{false, false, "/s/srv.exe", []string{"-a"}},
	} {
		name, args := launchCommand("/s/srv.exe", []string{"-a"}, c.wine, c.nixos)
		if name != c.name || !slices.Equal(args, c.args) {
			t.Errorf("wine %v nixos %v: %s %v", c.wine, c.nixos, name, args)
		}
	}
}

// A game that saves in its user's home: linkData links saves/ into the
// instance's own home folder, and again after that folder is deleted.
func TestLinkDataHomeSaves(t *testing.T) {
	g := game.Game{Launch: map[string]game.Launch{runtime.GOOS: {Command: "srv", ConfigDir: "cfg", SavesDir: "data/saves", HomeSaves: true}}}
	inst := instance.Instance{Name: "main", Dir: t.TempDir()}
	if err := linkData(inst, g); err != nil {
		t.Fatal(err)
	}
	world := filepath.Join(inst.SavesDir(), "world.sav")
	if err := os.WriteFile(filepath.Join(inst.HomeDir(), "data", "saves", "world.sav"), []byte("w"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(world); err != nil {
		t.Fatal("a save in the home folder is not in saves/:", err)
	}
	if err := os.RemoveAll(inst.HomeDir()); err != nil {
		t.Fatal(err)
	}
	if err := linkData(inst, g); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(inst.HomeDir(), "data", "saves", "world.sav")); err != nil || string(b) != "w" {
		t.Fatalf("after deleting the home folder: %q, %v", b, err)
	}
}

func TestFindFold(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "World"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := findFold(dir, "world"); err != nil || got != filepath.Join(dir, "World") {
		t.Fatalf("other case: %q, %v", got, err)
	}
	if got, err := findFold(dir, "none"); err != nil || got != "" {
		t.Fatalf("missing: %q, %v", got, err)
	}
	if err := os.Mkdir(filepath.Join(dir, "world"), 0o755); err != nil {
		return // a filesystem that ignores case can't hold both
	}
	if got, err := findFold(dir, "world"); err != nil || got != filepath.Join(dir, "world") {
		t.Fatalf("exact name beside another case: %q, %v", got, err)
	}
}

func TestSetWorld(t *testing.T) {
	const conf = "{\n  \"SessionName\": \"World\",\n  \"SaveGameInterval\": \"300\",\n  \"StartNewGame\": \"%s\",\n  \"LoadSavedGame\": \"%s\",\n  \"SaveGameName\": \"AutoSave0.sav\"\n}\n"
	created, loaded := fmt.Sprintf(conf, "true", "false"), fmt.Sprintf(conf, "false", "true")
	for _, c := range []struct {
		name, config, saves string // saves: a file or, ending in /, a folder to make in saves/
		want, wantErr       string // want: the config after, "" for unchanged
	}{
		{"no save", loaded, "", created, ""},
		{"another session", loaded, "Other/AutoSave0.sav", created, ""},
		{"saved", created, "World/AutoSave0.sav", loaded, ""},
		{"saved in another case", created, "world/autosave0.sav", loaded, ""},
		{"byte order mark", "\xef\xbb\xbf" + created, "World/AutoSave0.sav", "\xef\xbb\xbf" + loaded, ""},
		{"session without the save", created, "World/Other.sav", "", "has no AutoSave0.sav"},
		{"empty session", created, "World/", "", "has no AutoSave0.sav"},
		{"not JSON", "{oops", "", "", "not a JSON object"},
		{"not an object", "[]", "", "", "not a JSON object"},
		{"null", "null", "", "", "SessionName must be"},
		{"session leaves saves", strings.Replace(created, "World", "../World", 1), "", "", "SessionName must be"},
		{"parent session", strings.Replace(created, "World", "..", 1), "", "", "SessionName must be"},
		{"empty session name", strings.Replace(created, "World", "", 1), "", "", "SessionName must be"},
		{"another save name", strings.Replace(created, "AutoSave0.sav", "Old.sav", 1), "World/AutoSave0.sav", loaded, ""},
		{"session not a string", strings.Replace(created, `"World"`, "5", 1), "", "", "SessionName must be"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := game.StarRupture
			g.Launch = map[string]game.Launch{runtime.GOOS: g.Launch["linux"]} // macOS runs this test too
			inst := instance.Instance{Name: "main", Dir: t.TempDir()}
			// A fresh instance gets the game's text and links, for files that don't exist yet too.
			if err := linkData(inst, g); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(inst.ConfigDir(), "DSSettings.txt")
			if b, err := os.ReadFile(file); err != nil || string(b) != g.ConfigText {
				t.Fatalf("fresh config %q, %v", b, err)
			}
			if err := os.WriteFile(filepath.Join(inst.ServerDir(), "Password.json"), []byte("p"), 0o644); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(filepath.Join(inst.ConfigDir(), "Password.json")); err != nil || string(b) != "p" {
				t.Fatalf("password file in config/: %q, %v", b, err)
			}
			if err := os.WriteFile(file, []byte(c.config), 0o644); err != nil {
				t.Fatal(err)
			}
			if c.saves != "" {
				p := filepath.Join(inst.SavesDir(), filepath.FromSlash(c.saves))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if strings.HasSuffix(c.saves, "/") {
					if err := os.MkdirAll(p, 0o755); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(p, []byte("w"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := linkData(inst, g); err != nil { // keeps an existing config
				t.Fatal(err)
			}
			err := setWorld(inst, g)
			if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
			want := c.want
			if want == "" {
				want = c.config
			}
			if b, _ := os.ReadFile(file); string(b) != want {
				t.Fatalf("config\n%s\nwant\n%s", b, want)
			}
		})
	}
}

// A game with a config folder gets its text in a named file there, once.
func TestLinkDataConfigText(t *testing.T) {
	g := game.Game{
		Launch:     map[string]game.Launch{runtime.GOOS: {Command: "srv", ConfigDir: "cfg", SavesDir: "saves"}},
		ConfigText: "first", DefaultConfigName: "x.ini",
	}
	inst := instance.Instance{Name: "main", Dir: t.TempDir()}
	seen := filepath.Join(inst.ServerDir(), "cfg", "x.ini") // where the server reads it
	for _, want := range []string{"first", "edited"} {
		if err := linkData(inst, g); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(seen); err != nil || string(b) != want {
			t.Fatalf("got %q, %v, want %q", b, err, want)
		}
		if err := os.WriteFile(filepath.Join(inst.ConfigDir(), "x.ini"), []byte("edited"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
