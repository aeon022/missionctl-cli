package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/aeon022/missionctl-core/theme"
	"github.com/spf13/cobra"
)

// `missionctl theme <name>` switches one palette everywhere it is installed: the terminal
// suite (theme.yaml), kitty (when ~/.config/kitty/themes has <name>-dark/-light.conf) and
// every Obsidian vault with the missionctl theme (Style Manager / Style Settings value).
var themeCmd = &cobra.Command{
	Use:   "theme [name]",
	Short: "Switch the colour theme for the suite, kitty and Obsidian at once",
	Long: "Without a name: list the themes. With a name: set it for the terminal suite,\n" +
		"kitty (if its theme files exist) and all Obsidian vaults using the missionctl theme.\n" +
		"\"" + theme.Seasonal + "\" follows the year (Zen haru, natsu, autumn Zen, fuyu).",
	Args: cobra.MaximumNArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if len(args) == 0 {
			for _, n := range theme.Presets() {
				mark := "  "
				if n == theme.Current() {
					mark = "● "
				}
				fmt.Println(mark + n)
			}
			return nil
		}
		name := strings.ToLower(strings.TrimSpace(args[0]))
		res, err := switchTheme(home, name, time.Now())
		if err != nil {
			return err
		}
		for _, line := range res {
			fmt.Println(line)
		}
		return nil
	},
}

func init() { rootCmd.AddCommand(themeCmd) }

// switchTheme applies name everywhere and reports what changed, one line per target.
func switchTheme(home, name string, now time.Time) ([]string, error) {
	palette := theme.Resolve(name, now)
	if err := theme.Save(name); err != nil {
		return nil, err
	}
	out := []string{"suite: " + name}
	if palette != name {
		out[0] += " (now " + palette + ")"
	}
	if ok, err := kittyTheme(home, palette); err != nil {
		out = append(out, "kitty: "+err.Error())
	} else if ok {
		out = append(out, "kitty: "+palette)
	}
	for _, v := range obsidianVaults(home) {
		switch ok, err := obsidianTheme(v, palette); {
		case err != nil:
			out = append(out, "obsidian "+filepath.Base(v)+": "+err.Error())
		case ok:
			out = append(out, "obsidian "+filepath.Base(v)+": mc-"+palette+" (takes effect after reloading Obsidian)")
		}
	}
	return out, nil
}

// kittyTheme copies <name>-dark/-light(/-font).conf the way kitty's own theme files are
// switched: the *.auto.conf win over current-theme.conf, so all of them are replaced.
// Returns false when kitty has no theme files of that name.
func kittyTheme(home, name string) (bool, error) {
	dir := filepath.Join(home, ".config", "kitty")
	dark, light := filepath.Join(dir, "themes", name+"-dark.conf"), filepath.Join(dir, "themes", name+"-light.conf")
	if !exists(dark) || !exists(light) {
		return false, nil
	}
	copies := map[string]string{"current-theme.conf": dark, "dark-theme.auto.conf": dark,
		"no-preference-theme.auto.conf": dark, "light-theme.auto.conf": light}
	if font := filepath.Join(dir, "themes", name+"-font.conf"); exists(font) {
		copies["current-font.conf"] = font
	}
	for dst, src := range copies {
		data, err := os.ReadFile(src)
		if err != nil {
			return false, err
		}
		if err := os.WriteFile(filepath.Join(dir, dst), data, 0o644); err != nil {
			return false, err
		}
	}
	reloadKitty()
	return true, nil
}

// reloadKitty makes running kitty windows re-read their config (no kitty running is fine).
var reloadKitty = func() { _ = exec.Command("pkill", "-USR1", "-x", "kitty").Run() }

// obsidianVaults lists the vaults Obsidian knows about (macOS, Linux and Flatpak config).
func obsidianVaults(home string) []string {
	cfgs := []string{filepath.Join(home, ".config", "obsidian", "obsidian.json"),
		filepath.Join(home, ".var", "app", "md.obsidian.Obsidian", "config", "obsidian", "obsidian.json")}
	if runtime.GOOS == "darwin" {
		cfgs = append([]string{filepath.Join(home, "Library", "Application Support", "obsidian", "obsidian.json")}, cfgs...)
	}
	var out []string
	seen := map[string]bool{}
	for _, c := range cfgs {
		data, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		var cfg struct {
			Vaults map[string]struct {
				Path string `json:"path"`
			} `json:"vaults"`
		}
		if json.Unmarshal(data, &cfg) != nil {
			continue
		}
		for _, v := range cfg.Vaults {
			if !seen[v.Path] {
				seen[v.Path] = true
				out = append(out, v.Path)
			}
		}
	}
	return out
}

const obsidianPaletteKey = "missionctl-theme@@mc-palette"

// obsidianTheme sets the scheme in a vault that has the missionctl theme installed and the
// scheme in its theme.css. Other settings in the plugin's data.json are kept.
func obsidianTheme(vault, name string) (bool, error) {
	css, err := os.ReadFile(filepath.Join(vault, ".obsidian", "themes", "missionctl", "theme.css"))
	if err != nil || !strings.Contains(string(css), "value: mc-"+name+"\n") {
		return false, nil
	}
	changed := false
	for _, plugin := range []string{"style-manager", "obsidian-style-settings"} {
		path := filepath.Join(vault, ".obsidian", "plugins", plugin, "data.json")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		settings := map[string]any{}
		if err := json.Unmarshal(data, &settings); err != nil {
			return changed, fmt.Errorf("%s: %w", plugin, err)
		}
		settings[obsidianPaletteKey] = "mc-" + name
		data, _ = json.MarshalIndent(settings, "", "  ")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
