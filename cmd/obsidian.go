package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
)

// `missionctl obsidian install` puts the missionctl plugin and theme from their latest GitHub
// releases into Obsidian vaults. It never enables anything and keeps the plugin's data.json.
const obsidianReleases = "https://github.com/aeon022"

var (
	obsidianVault string
	obsidianForce bool
)

var obsidianCmd = &cobra.Command{Use: "obsidian", Short: "missionctl for Obsidian: plugin and theme"}

var obsidianInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Install or update the missionctl plugin and theme in your Obsidian vaults",
	Long: "Downloads the latest plugin and theme releases and puts them into every vault Obsidian\n" +
		"knows (or only --vault PATH). Your plugin settings stay; nothing is enabled for you:\n" +
		"turn them on under Settings → Community plugins and Settings → Appearance → Themes.",
	Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		vaults := obsidianVaults(home)
		if obsidianVault != "" {
			vaults = []string{obsidianVault}
		}
		if len(vaults) == 0 {
			return fmt.Errorf("no Obsidian vault found — open one in Obsidian first or pass --vault PATH")
		}
		out, err := installObsidian(obsidianReleases, vaults, obsidianForce)
		for _, line := range out {
			fmt.Println(line)
		}
		return err
	},
}

func init() {
	obsidianInstallCmd.Flags().StringVar(&obsidianVault, "vault", "", "install into this vault only")
	obsidianInstallCmd.Flags().BoolVar(&obsidianForce, "force", false, "also replace a missionctl plugin that is not this release (e.g. a private build)")
	obsidianCmd.AddCommand(obsidianInstallCmd)
	rootCmd.AddCommand(obsidianCmd)
}

type obsidianFile struct{ repo, name, dir string }

var obsidianFiles = []obsidianFile{
	{"missionctl-obsidian-plugin", "main.js", "plugins"},
	{"missionctl-obsidian-plugin", "manifest.json", "plugins"},
	{"missionctl-obsidian-plugin", "styles.css", "plugins"},
	{"missionctl-obsidian-theme", "theme.css", "themes"},
	{"missionctl-obsidian-theme", "manifest.json", "themes"},
}

// installObsidian downloads every file first and writes only when all of them arrived, so a
// failed download never leaves a half-updated plugin behind.
func installObsidian(base string, vaults []string, force bool) ([]string, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	data := make([][]byte, len(obsidianFiles))
	for i, f := range obsidianFiles {
		b, err := download(client, fmt.Sprintf("%s/%s/releases/latest/download/%s", base, f.repo, f.name))
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", f.repo, f.name, err)
		}
		data[i] = b
	}
	var out []string
	for _, v := range vaults {
		if _, err := os.Stat(filepath.Join(v, ".obsidian")); err != nil {
			out = append(out, v+": not an Obsidian vault, skipped")
			continue
		}
		if !force && otherBuild(filepath.Join(v, ".obsidian", "plugins", "missionctl", "manifest.json")) {
			out = append(out, v+": has a different missionctl plugin build, skipped (use --force to replace it)")
			continue
		}
		for i, f := range obsidianFiles {
			dir := filepath.Join(v, ".obsidian", f.dir, "missionctl")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return out, err
			}
			if err := os.WriteFile(filepath.Join(dir, f.name), data[i], 0o644); err != nil {
				return out, err
			}
		}
		out = append(out, v+": plugin and theme installed")
	}
	return out, nil
}

const obsidianMaxFile = 5 << 20

func download(c *http.Client, url string) ([]byte, error) {
	resp, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, obsidianMaxFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > obsidianMaxFile {
		return nil, fmt.Errorf("larger than %d MB", obsidianMaxFile>>20)
	}
	return b, nil
}

// otherBuild reports an installed missionctl plugin that is not the public release
// (the public manifest links to missionctl.sh); a missing manifest is not another build.
func otherBuild(manifest string) bool {
	b, err := os.ReadFile(manifest)
	if err != nil {
		return false
	}
	var m struct {
		AuthorURL string `json:"authorUrl"`
	}
	return json.Unmarshal(b, &m) != nil || m.AuthorURL != "https://missionctl.sh"
}
