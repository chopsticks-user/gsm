package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	iofs "io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/chopsticks-user/gsm/internal/addon"
	"github.com/chopsticks-user/gsm/internal/fsutil"
	"github.com/chopsticks-user/gsm/internal/game"
	"github.com/chopsticks-user/gsm/internal/gitrepo"
	"github.com/chopsticks-user/gsm/internal/instance"
	"github.com/chopsticks-user/gsm/internal/steam"
)

func cmdGame(e env, args []string) error {
	if len(args) == 1 && args[0] == "list" {
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "GAME\tTITLE\tPLATFORMS")
		for _, g := range game.All() {
			fmt.Fprintf(w, "%s\t%s\t%s\n", g.Name, g.Title, strings.Join(g.Platforms(), ", "))
		}
		return w.Flush()
	}
	if len(args) == 2 && args[0] == "show" {
		g, err := game.Get(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("name:          %s\ntitle:         %s\nsteam app:     %s\nplatforms:     %s\ndefault port:  %d\n",
			g.Name, g.Title, g.SteamAppID, strings.Join(g.Platforms(), ", "), g.DefaultPort)
		fmt.Printf("args:          %s\nsettings:      %s\nstop timeout:  %s\n",
			strings.Join(g.Args, " "), settingsLine(g), g.StopWait(runtime.GOOS))
		if len(g.ExtraPorts) > 0 {
			fmt.Printf("ports used:    %s by default; the others follow the port\n", joinPorts(g.Ports(g.DefaultPort), "and"))
		}
		if f := g.Launch[runtime.GOOS].ConfigFile; f != "" {
			fmt.Printf("config file:   %s\n", f)
		}
		if g.Launch[runtime.GOOS].Wine {
			fmt.Println("runs through:  Wine (Windows build)")
		}
		if g.StopSignal != 0 && runtime.GOOS != "windows" { // Windows always gets Ctrl+Break
			fmt.Printf("stop signal:   %s\n", g.Signal())
		}
		if g.ConfigPortKey != "" {
			fmt.Printf("port key:      %s (set to the instance's port before each start)\n", g.ConfigPortKey)
		}
		if w := g.World; w != nil {
			fmt.Printf("world keys:    %s, %s, %s (set before each start: load the saved world, or create it)\n", w.New, w.Load, w.Save)
		}
		return nil
	}
	return errors.New("usage: gsm game list | show <game>")
}

func cmdList(e env, args []string) error {
	all, err := instance.List(e.home)
	if err != nil && len(all) == 0 {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tGAME\tPORT\tADDONS")
	for _, i := range all {
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", i.Name, i.Game, i.Port, strings.Join(i.Addons, ","))
	}
	return errors.Join(err, w.Flush())
}

func cmdCreate(e env, args []string) error {
	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	port := fs.Int("port", 0, "game port (default: the game's, or the next free one)")
	var sets multiFlag
	fs.Var(&sets, "set", "setting k=v (repeatable)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := wantArgs(pos, 2, "create <game> <name> [--port N] [--set k=v]"); err != nil {
		return err
	}
	g, err := game.Get(pos[0])
	if err != nil {
		return err
	}
	if !g.Supports(runtime.GOOS) {
		return fmt.Errorf("%s ships no dedicated server for %s (supported: %s)",
			g.Title, runtime.GOOS, strings.Join(g.Platforms(), ", "))
	}
	name := pos[1]
	if err := instance.ValidName(name); err != nil {
		return err
	}

	settings := map[string]string{}
	keys := g.SetKeys()
	for _, s := range sets {
		k, v, ok := strings.Cut(s, "=")
		if !ok || !slices.Contains(keys, k) {
			return fmt.Errorf("bad --set %q (%s --set keys: %s; use --port for the port)",
				s, g.Name, strings.Join(keys, ", "))
		}
		settings[k] = v
	}

	// Mkdir (not MkdirAll) on the instance dir fails if the name is taken,
	// including by another game, which keeps names unique across games.
	dir := filepath.Join(instance.Root(e.home), name)
	if err := os.MkdirAll(instance.Root(e.home), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, iofs.ErrExist) {
			return fmt.Errorf("instance %q already exists", name)
		}
		return err
	}
	existing, err := instance.List(e.home)
	if err != nil {
		os.Remove(dir)
		return err
	}
	var used []int
	for _, i := range existing {
		eg, _ := game.Get(i.Game) // an unknown game has no extra ports
		used = append(used, eg.Ports(i.Port)...)
	}
	want := *port
	if want == 0 {
		want = g.DefaultPort
	}
	p := instance.NextPort(g, want, used)
	for _, n := range g.Ports(p) {
		if n < 1 || n > 65535 {
			os.Remove(dir)
			return fmt.Errorf("port %d is out of range (1 to 65535)", n)
		}
	}
	if p != want {
		fmt.Printf("port %s is used by another instance, using %s\n", joinPorts(g.Ports(want), "or"), joinPorts(g.Ports(p), "and"))
	}

	inst := instance.Instance{
		Name: name,
		Dir:  dir,
		Config: instance.Config{
			Game: g.Name, Port: p, Settings: settings,
			Retention: instance.Retention{Keep: 50},
		},
	}
	if len(inst.Settings) == 0 {
		inst.Settings = nil
	}
	if err := setUpInstance(inst, g); err != nil {
		// Nothing in the new directory belongs to the user yet.
		os.RemoveAll(inst.Dir)
		return err
	}
	fmt.Printf("created %s (%s, port %s)\nstart it with: gsm start %s\n", name, g.Title, joinPorts(g.Ports(p), "and"), name)
	return nil
}

// joinPorts writes ports as "7777 and 8888".
func joinPorts(ports []int, word string) string {
	return strings.Trim(strings.ReplaceAll(fmt.Sprint(ports), " ", " "+word+" "), "[]")
}

func setUpInstance(inst instance.Instance, g game.Game) error {
	for _, d := range []string{inst.ConfigDir(), inst.SavesDir(), inst.ServerDir(), filepath.Dir(inst.LogFile())} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	fmt.Printf("installing %s with steamcmd (this can take a while)...\n", g.Title)
	if err := steam.Install(inst.ServerDir(), g.SteamAppID, g.InstallPlatform(runtime.GOOS), os.Stdout); err != nil {
		return err
	}
	if g.DefaultConfig != "" {
		if empty, err := fsutil.IsEmptyDir(inst.ConfigDir()); err != nil {
			return err
		} else if empty {
			src := filepath.Join(inst.ServerDir(), g.DefaultConfig)
			if _, err := os.Stat(src); err == nil {
				if err := fsutil.CopyFile(src, filepath.Join(inst.ConfigDir(), g.DefaultConfigName)); err != nil {
					return err
				}
			}
		}
	}
	if err := linkData(inst, g); err != nil {
		return err
	}
	if err := inst.Save(); err != nil {
		return err
	}
	if err := inst.WriteGitignore(); err != nil {
		return err
	}
	repo, err := gitrepo.Init(inst.Dir)
	if err != nil {
		return err
	}
	_, err = repo.CommitAll("create " + inst.Name)
	return err
}

// linkData links config/ (or the config files in it) and saves/ into the
// paths the server expects, in the install or its home folder, so both stay
// disposable, writes the config file if the game needs gsm to, and sets the
// port in one that holds it.
func linkData(inst instance.Instance, g game.Game) error {
	l := g.Launch[runtime.GOOS]
	if l.ConfigFile != "" {
		file := filepath.Join(inst.ConfigDir(), path.Base(l.ConfigFile))
		if err := fsutil.LinkFileTo(filepath.Join(inst.ServerDir(), filepath.FromSlash(l.ConfigFile)), file); err != nil {
			return err
		}
		if err := writeConfigText(file, g.ConfigText); err != nil {
			return err
		}
		if g.ConfigPortKey != "" {
			if err := fsutil.SetJSON(file, g.ConfigPortKey, inst.Port); err != nil {
				return err
			}
		}
	} else if err := fsutil.LinkTo(filepath.Join(inst.ServerDir(), filepath.FromSlash(l.ConfigDir)), inst.ConfigDir()); err != nil {
		return err
	} else if err := writeConfigText(filepath.Join(inst.ConfigDir(), g.DefaultConfigName), g.ConfigText); err != nil {
		return err
	}
	for _, f := range l.LinkFiles {
		if err := fsutil.LinkFileTo(filepath.Join(inst.ServerDir(), filepath.FromSlash(f)), filepath.Join(inst.ConfigDir(), path.Base(f))); err != nil {
			return err
		}
	}
	base := inst.ServerDir()
	if l.HomeSaves {
		base = inst.HomeDir()
	}
	return fsutil.LinkTo(filepath.Join(base, filepath.FromSlash(l.SavesDir)), inst.SavesDir())
}

// writeConfigText writes a game's ConfigText to file if it has one and the
// file is missing.
func writeConfigText(file, text string) error {
	if text == "" {
		return nil
	}
	if _, err := os.Stat(file); !errors.Is(err, iofs.ErrNotExist) {
		return err
	}
	return fsutil.WriteAtomic(file, []byte(text), 0o644)
}

// setWorld tells a server that needs it (game.WorldKeys) to load the world its
// config names, or to create it when saves/ doesn't have it. The server
// refuses to create one over an existing session folder and then runs without
// a world, so a folder that lacks the named save is an error.
func setWorld(inst instance.Instance, g game.Game) error {
	w := g.World
	if w == nil {
		return nil
	}
	file := filepath.Join(inst.ConfigDir(), path.Base(g.Launch[runtime.GOOS].ConfigFile))
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &cfg); err != nil {
		return fmt.Errorf("%s: not a JSON object: %w", file, err)
	}
	name, _ := cfg[w.Session].(string)
	// One plain file name, so it can't lead out of saves/ on any OS.
	if name == "" || strings.ContainsAny(name, `/\:*?"<>|`) || strings.HasSuffix(name, ".") || strings.TrimSpace(name) != name {
		return fmt.Errorf("%s: %s must be a folder name in quotes, not %v", file, w.Session, cfg[w.Session])
	}
	session, err := findFold(inst.SavesDir(), name)
	if err != nil {
		return err
	}
	if session != "" {
		if save, err := findFold(session, w.SaveFile); err != nil {
			return err
		} else if save == "" {
			return fmt.Errorf("%s has no %s, so the server can neither load that world nor create a new one: restore a snapshot, rename the save you want to %s, or set %s in %s to a new name",
				session, w.SaveFile, w.SaveFile, w.Session, file)
		}
	}
	load := session != ""
	return errors.Join(
		fsutil.SetJSON(file, w.New, strconv.FormatBool(!load)),
		fsutil.SetJSON(file, w.Load, strconv.FormatBool(load)),
		fsutil.SetJSON(file, w.Save, w.SaveFile))
}

// findFold returns the path of the entry of dir called name, or else of one
// that differs only in case, as Windows and Wine do; "" if there is none.
func findFold(dir, name string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	found := ""
	for _, e := range entries {
		if e.Name() == name || found == "" && strings.EqualFold(e.Name(), name) {
			found = filepath.Join(dir, e.Name())
		}
	}
	return found, nil
}

func cmdDoctor(e env, args []string) error {
	var problems []string
	ok := func(format string, a ...any) { fmt.Printf("ok       "+format+"\n", a...) }
	bad := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		fmt.Println("MISSING  " + msg)
		problems = append(problems, msg)
	}
	tool := func(name, why string) {
		if p, err := exec.LookPath(name); err == nil {
			ok("%s (%s)", name, p)
		} else {
			bad("%s: %s", name, why)
		}
	}
	fmt.Printf("home     %s\n", e.home)
	tool("git", "needed for config history")
	tool(steam.Command, "needed to install and update servers")
	if steam.IsNixOS() {
		tool("steam-run", "needed to run Steam servers on NixOS")
		userHome, _ := os.UserHomeDir()
		if p, err := steam.FindSteamclient(userHome); err == nil {
			ok("steamclient.so (%s)", p)
		} else {
			bad("%v", err)
		}
	}
	all, err := instance.List(e.home)
	if err != nil {
		return err
	}
	for _, i := range all {
		if g, err := game.Get(i.Game); err == nil && g.Launch[runtime.GOOS].Wine {
			tool("wine", "needed to run "+g.Title+" on "+runtime.GOOS)
			break
		}
	}
	needed := map[string]bool{}
	for _, i := range all {
		for _, a := range i.Addons {
			needed[a] = true
		}
	}
	for a := range needed {
		if p := addon.Problems(a); len(p) > 0 {
			for _, msg := range p {
				bad("%s", msg)
			}
		} else {
			ok("addon %s", a)
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d problem(s) found", len(problems))
	}
	return nil
}

// settingsLine describes what an instance of g can set at create.
func settingsLine(g game.Game) string {
	keys := g.SetKeys()
	if len(keys) == 0 {
		return "none; port with --port"
	}
	return strings.Join(keys, ", ") + " (set with --set k=v); port with --port"
}
