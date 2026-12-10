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
	client := obsidianClient()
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
		if err := writeVault(v, data); err != nil {
			out = append(out, v+": "+err.Error())
			continue
		}
		out = append(out, v+": plugin and theme installed")
	}
	return out, nil
}

// writeVault puts every file next to its target first and renames them only when all are
// written: no half-updated plugin, and a symlinked target is replaced, never followed.
func writeVault(v string, data [][]byte) error {
	tmps := make([]string, len(obsidianFiles))
	defer func() {
		for _, t := range tmps {
			if t != "" {
				_ = os.Remove(t)
			}
		}
	}()
	for i, f := range obsidianFiles {
		dir := filepath.Join(v, ".obsidian", f.dir, "missionctl")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		t, err := os.CreateTemp(dir, ".mc-*")
		if err != nil {
			return err
		}
		tmps[i] = t.Name()
		_, err = t.Write(data[i])
		if cerr := t.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Chmod(t.Name(), 0o644)
		}
		if err != nil {
			return err
		}
	}
	for i, f := range obsidianFiles {
		if err := os.Rename(tmps[i], filepath.Join(v, ".obsidian", f.dir, "missionctl", f.name)); err != nil {
			return err
		}
		tmps[i] = ""
	}
	return nil
}

// obsidianClient refuses to leave HTTPS on a redirect: the plugin runs with full Node rights.
func obsidianClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" {
			return fmt.Errorf("redirect to %s refused", r.URL.Scheme)
		}
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		return nil
	}}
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
