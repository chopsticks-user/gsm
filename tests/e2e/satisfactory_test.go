//go:build linux

package e2e

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chopsticks-user/gsm/tests/internal/harness"
)

// TestSatisfactory runs a server that saves in its user's home folder and
// needs a second port: each instance gets a home and a port pair of its own,
// and the user's own save folder is never touched.
func TestSatisfactory(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	own := filepath.Join(h.UserHome, ".config", "Epic", "FactoryGame", "Saved", "SaveGames", "server", "mine.sav")
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("my own world"), 0o644); err != nil {
		t.Fatal(err)
	}

	harness.MustContain(t, h.OK("create", "satisfactory", "main", "--set", "players=6"), "created main (Satisfactory, port 7777 and 8888)")
	harness.MustContain(t, h.OK("create", "satisfactory", "second"),
		"port 7777 or 8888 is used by another instance, using 7778 and 8889", "created second (Satisfactory, port 7778 and 8889)")
	// main's second port is taken for every game, and a clash the other way
	// round is seen too: 8213's second port, 9324, belongs to an instance.
	harness.MustContain(t, h.OK("create", "palworld", "pal", "--port", "8888"), "port 8890")
	harness.MustContain(t, h.OK("create", "palworld", "pal2", "--port", "9324"), "port 9324")
	harness.MustContain(t, h.OK("create", "satisfactory", "third", "--port", "8213"), "port 8214 and 9325")
	harness.MustContain(t, h.Fails("create", "satisfactory", "high", "--port", "65000"), "port 66111 is out of range")
	if _, err := os.Stat(h.Inst("high")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the refused create left its folder behind (%v)", err)
	}

	h.OK("start", "main", "second")
	for name, port := range map[string]string{"main": "-Port=7777 -ReliablePort=8888 -ini:Game:[/Script/Engine.GameSession]:MaxPlayers=6", "second": "-Port=7778 -ReliablePort=8889"} {
		save := h.Inst(name, "saves", harness.SatisfactorySave)
		harness.WaitFor(t, name+"'s first save", func() bool { _, err := os.Stat(save); return err == nil })
		harness.MustContain(t, h.OK("logs", name), port)
	}
	harness.MustContain(t, h.OK("stop", "main"), "main: stopped", "main: snapshot")
	h.OK("stop", "second")

	// The home folder is disposable, and a restore brings the world back.
	save := h.Inst("main", "saves", harness.SatisfactorySave)
	id := h.SnapshotID("main", "stop")
	want := harness.ReadFile(t, save)
	if err := os.WriteFile(save, []byte("corrupted"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(h.Inst("main", "home")); err != nil {
		t.Fatal(err)
	}
	h.OK("save", "restore", "main", id)
	if got := harness.ReadFile(t, save); got != want {
		t.Fatalf("restored save = %q, want %q", got, want)
	}
	h.OK("start", "main")
	harness.WaitFor(t, "a save through the new home folder", func() bool { return strings.HasPrefix(harness.ReadFile(t, save), "tick") })
	h.OK("stop", "main")
	harness.MustContain(t, h.OK("update", "main"), "already up to date")

	entries, err := os.ReadDir(filepath.Dir(own))
	if err != nil || len(entries) != 1 || harness.ReadFile(t, own) != "my own world" {
		t.Fatalf("the user's own saves changed: %v, %v", entries, err)
	}
}
