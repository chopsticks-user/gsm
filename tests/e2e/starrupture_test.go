//go:build linux

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chopsticks-user/gsm/tests/internal/harness"
)

// TestStarRupture runs StarRupture's Windows server through Wine: gsm writes
// the settings file the server needs, has it create a world on the first start
// and load it on later ones, also after a restore, and refuses a start that
// would leave the server without a world.
func TestStarRupture(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	cfg := h.Inst("main", "config", "DSSettings.txt")
	save := h.Inst("main", "saves", "World", "AutoSave0.sav")
	saved := func(lines string) {
		t.Helper()
		harness.WaitFor(t, "the save "+lines, func() bool { b, _ := os.ReadFile(save); return string(b) == lines })
	}

	h.OK("create", "satisfactory", "factory") // the same default port
	harness.MustContain(t, h.OK("create", "starrupture", "main"), "created main (StarRupture, port 7778)")
	harness.MustContain(t, h.OK("create", "starrupture", "second"), "port 7779")
	harness.MustContain(t, h.OK("game", "show", "starrupture"), "Wine", "StartNewGame, LoadSavedGame, SaveGameName")

	h.OK("start", "main", "second")
	saved("new world\n")
	harness.MustContain(t, h.OK("logs", "main"), "created world World", "-Port=7778 -RCWebControlDisable -RCWebInterfaceDisable")
	harness.MustContain(t, h.OK("logs", "second"), "created world World", "-Port=7779")
	if fi, err := os.Lstat(h.Inst("main", "config", "Password.json")); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("the password file is not in config/: %v, %v", fi, err)
	}
	harness.MustContain(t, h.OK("stop", "main", "second"), "main: stopped", "main: snapshot")
	first := h.SnapshotID("main", "stop")

	h.OK("start", "main")
	saved("new world\nloaded\n")
	harness.MustContain(t, harness.ReadFile(t, cfg), `"StartNewGame": "false"`, `"LoadSavedGame": "true"`)
	h.OK("stop", "main")

	h.OK("save", "restore", "main", first)
	h.OK("start", "main")
	saved("new world\nloaded\n")
	h.OK("stop", "main")
	h.OK("update", "main")
	if dest, err := os.Readlink(h.Inst("main", "server", "DSSettings.txt")); err != nil || dest != cfg {
		t.Fatalf("after update the install links its config to %q (%v), want %s", dest, err, cfg)
	}

	// A session folder without the named save: the server could do nothing with it.
	old := filepath.Join(filepath.Dir(save), "Old.sav")
	if err := os.Rename(save, old); err != nil {
		t.Fatal(err)
	}
	harness.MustContain(t, h.Fails("start", "main"), "has no AutoSave0.sav")
	if h.Status()["main"].Running {
		t.Fatal("main runs after a refused start")
	}
	// The server saves only to AutoSave0.sav, so gsm puts that name back in the config.
	if err := os.Rename(old, save); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(strings.Replace(harness.ReadFile(t, cfg), "AutoSave0.sav", "Old.sav", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	h.OK("start", "main")
	saved("new world\nloaded\nloaded\n")
	harness.MustContain(t, harness.ReadFile(t, cfg), `"SaveGameName": "AutoSave0.sav"`)
	h.OK("stop", "main")
}
