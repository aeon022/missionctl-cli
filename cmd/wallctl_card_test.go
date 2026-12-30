package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWallctlStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WALLCTL_DIR", dir)
	if got := wallStatus(time.Now()).text; got != "–  no video picked" {
		t.Errorf("fresh: %q", got)
	}
	write := func(name, content string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("config.json", `{"wallpaper":"random","saver":"/v/house in snow.mov"}`)
	write("current/wallpaper.src", "/v/snow | forest.mp4|123|456")
	write("current/saver.src", "/v/house in snow.mov|1|2")
	want := "snow | forest · random\nsaver: house in snow"
	if got := wallStatus(time.Now()).text; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
