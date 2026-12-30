package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// wallStatus reads wallctl's own files (it has no JSON command): config.json says what was picked,
// current/<slot>.src ("path|size|mtime") which video is in use, also for a random pick.
func wallStatus(_ time.Time) cardStatus {
	dir := os.Getenv("WALLCTL_DIR")
	if dir == "" {
		dir = expandHome("~/.config/wallctl")
	}
	var cfg struct{ Wallpaper, Saver string }
	if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	video := func(slot, picked string) string {
		b, err := os.ReadFile(filepath.Join(dir, "current", slot+".src"))
		if err != nil || picked == "" {
			return ""
		}
		parts := strings.Split(string(b), "|")
		base := filepath.Base(strings.Join(parts[:max(len(parts)-2, 1)], "|"))
		name := strings.TrimSuffix(base, filepath.Ext(base))
		// file names are not ours: no control characters on screen
		name = strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f {
				return -1
			}
			return r
		}, name)
		if picked == "random" {
			name += " · random"
		}
		return name
	}
	wall, saver := video("wallpaper", cfg.Wallpaper), video("saver", cfg.Saver)
	if wall == "" && saver == "" {
		return cardStatus{text: "–  no video picked"}
	}
	if wall == "" {
		wall = "wallpaper off"
	}
	if saver != "" {
		wall += "\nsaver: " + saver
	}
	return cardStatus{text: wall}
}
