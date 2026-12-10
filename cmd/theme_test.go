package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSwitchThemeEverywhere(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	reloadKitty = func() {}
	write := func(p, s string) {
		p = filepath.Join(home, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	vault := filepath.Join(home, "Vault")
	write(".config/obsidian/obsidian.json", `{"vaults":{"a":{"path":"`+vault+`"}}}`)
	write("Library/Application Support/obsidian/obsidian.json", `{"vaults":{"a":{"path":"`+vault+`"}}}`)
	write("Vault/.obsidian/themes/missionctl/theme.css", "      - label: Zen Fuyu\n        value: mc-zen-fuyu\n")
	write("Vault/.obsidian/plugins/style-manager/data.json", `{"other":"kept","missionctl-theme@@mc-palette":"mc-signal"}`)
	write(".config/kitty/themes/zen-fuyu-dark.conf", "background #1b1814\n")
	write(".config/kitty/themes/zen-fuyu-light.conf", "background #f1ebe0\n")

	out, err := switchTheme(home, "zen-season", time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(out, "\n"), "kitty: zen-fuyu") {
		t.Errorf("kitty not switched: %v", out)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".config/kitty/light-theme.auto.conf")); string(b) != "background #f1ebe0\n" {
		t.Errorf("light auto conf: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".config/missionctl/theme.yaml")); !strings.Contains(string(b), "preset: zen-season") {
		t.Errorf("theme.yaml: %q", b)
	}
	var s map[string]any
	b, _ := os.ReadFile(filepath.Join(vault, ".obsidian/plugins/style-manager/data.json"))
	if json.Unmarshal(b, &s) != nil || s["missionctl-theme@@mc-palette"] != "mc-zen-fuyu" || s["other"] != "kept" {
		t.Errorf("obsidian data: %s", b)
	}

	// A scheme the vault's theme does not have leaves the vault alone.
	if out, _ := switchTheme(home, "nord", time.Now()); strings.Contains(strings.Join(out, "\n"), "obsidian") {
		t.Errorf("vault touched for unknown scheme: %v", out)
	}
}
