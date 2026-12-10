package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func releaseServer(t *testing.T, missing string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		if name == missing {
			http.NotFound(w, r)
			return
		}
		if name == "manifest.json" {
			_, _ = w.Write([]byte(`{"id":"missionctl","authorUrl":"https://missionctl.sh","from":"` + r.URL.Path + `"}`))
			return
		}
		_, _ = w.Write([]byte("// " + r.URL.Path))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestInstallObsidianKeepsSettings(t *testing.T) {
	home := t.TempDir()
	a, b := filepath.Join(home, "A"), filepath.Join(home, "B")
	settings := filepath.Join(a, ".obsidian", "plugins", "missionctl", "data.json")
	_ = os.MkdirAll(filepath.Dir(settings), 0o755)
	_ = os.WriteFile(settings, []byte(`{"taskList":"Work"}`), 0o644)
	_ = os.MkdirAll(filepath.Join(b, ".obsidian"), 0o755)
	enabled := filepath.Join(b, ".obsidian", "community-plugins.json")
	_ = os.WriteFile(enabled, []byte(`["other"]`), 0o644)

	out, err := installObsidian(releaseServer(t, "").URL, []string{a, b}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{a, b} {
		for _, f := range []string{"plugins/missionctl/main.js", "plugins/missionctl/manifest.json", "plugins/missionctl/styles.css", "themes/missionctl/theme.css", "themes/missionctl/manifest.json"} {
			if _, err := os.Stat(filepath.Join(v, ".obsidian", f)); err != nil {
				t.Errorf("%s: %s missing", filepath.Base(v), f)
			}
		}
	}
	if got, _ := os.ReadFile(settings); string(got) != `{"taskList":"Work"}` {
		t.Errorf("settings changed: %s", got)
	}
	if got, _ := os.ReadFile(enabled); string(got) != `["other"]` {
		t.Errorf("plugin enabled without asking: %s", got)
	}
	if m, _ := os.ReadFile(filepath.Join(a, ".obsidian", "themes", "missionctl", "manifest.json")); !strings.Contains(string(m), "missionctl-obsidian-theme") {
		t.Errorf("theme manifest came from the wrong repo: %s", m)
	}
	if len(out) != 2 {
		t.Errorf("want one line per vault, got %v", out)
	}
}

func TestInstallObsidianWritesNothingOnDownloadError(t *testing.T) {
	v := filepath.Join(t.TempDir(), "V")
	_ = os.MkdirAll(filepath.Join(v, ".obsidian"), 0o755)
	_, err := installObsidian(releaseServer(t, "styles.css").URL, []string{v}, false)
	if err == nil || !strings.Contains(err.Error(), "styles.css") {
		t.Fatalf("want error naming styles.css, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(v, ".obsidian", "plugins", "missionctl")); !os.IsNotExist(err) {
		t.Error("plugin folder written despite failed download")
	}
}

func TestInstallObsidianSkipsOtherBuildUnlessForced(t *testing.T) {
	v := filepath.Join(t.TempDir(), "V")
	own := filepath.Join(v, ".obsidian", "plugins", "missionctl", "manifest.json")
	_ = os.MkdirAll(filepath.Dir(own), 0o755)
	_ = os.WriteFile(own, []byte(`{"id":"missionctl","version":"1.0.0"}`), 0o644)
	srv := releaseServer(t, "")

	out, err := installObsidian(srv.URL, []string{v}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(own); !strings.Contains(string(got), `"1.0.0"`) || !strings.Contains(strings.Join(out, "\n"), "skipped") {
		t.Errorf("other build overwritten or not reported: %s / %v", got, out)
	}
	if _, err := installObsidian(srv.URL, []string{v}, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(own); !strings.Contains(string(got), "missionctl.sh") {
		t.Errorf("--force did not install: %s", got)
	}
}

func TestInstallObsidianNeverWritesThroughSymlinks(t *testing.T) {
	home := t.TempDir()
	victim := filepath.Join(home, ".zshrc")
	_ = os.WriteFile(victim, []byte("keep me"), 0o644)
	v := filepath.Join(home, "V")
	dir := filepath.Join(v, ".obsidian", "plugins", "missionctl")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"authorUrl":"https://missionctl.sh"}`), 0o644)
	_ = os.Symlink(victim, filepath.Join(dir, "main.js"))
	other := filepath.Join(home, "W")
	_ = os.MkdirAll(filepath.Join(other, ".obsidian"), 0o755)

	out, _ := installObsidian(releaseServer(t, "").URL, []string{v, other}, false)
	if got, _ := os.ReadFile(victim); string(got) != "keep me" {
		t.Fatalf("wrote through a symlink: %s", got)
	}
	if _, err := os.Stat(filepath.Join(other, ".obsidian", "plugins", "missionctl", "main.js")); err != nil {
		t.Errorf("a failing vault stopped the others: %v", out)
	}
}

func TestDownloadRefusesRedirectToHTTP(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("evil")) }))
	t.Cleanup(plain.Close)
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, plain.URL, http.StatusFound) }))
	t.Cleanup(tls.Close)
	c := obsidianClient()
	c.Transport = tls.Client().Transport
	if _, err := download(c, tls.URL+"/main.js"); err == nil {
		t.Fatal("followed a redirect from https to http")
	}
}
