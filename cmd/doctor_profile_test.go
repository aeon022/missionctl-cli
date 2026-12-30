package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

// budgetctl gives its active profile precedence over BUDGETCTL_DATA_DIR; doctor, status and the
// dashboard warnings have to look at the same file.
func TestBudgetctlProfilePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	legacy := filepath.Join(home, "sync")
	t.Setenv("BUDGETCTL_DATA_DIR", legacy)

	config := filepath.Join(home, ".config", "budgetctl", "budgetctl.yaml")
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ yaml, want string }{
		"own folder": {"active_profile: privat\nprofiles:\n    privat:\n        data_dir: ~/sync/privat\n",
			filepath.Join(home, "sync", "privat", "budget.db")},
		"private folder": {"active_profile: work\nprofiles:\n    work: {}\n",
			filepath.Join(home, ".local", "share", "budgetctl", "profiles", "work", "budget.db")},
		"no active profile": {"profiles:\n    privat:\n        data_dir: ~/sync/privat\n",
			filepath.Join(legacy, "budget.db")},
	} {
		if err := os.WriteFile(config, []byte(c.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := expandHome(resolvedToolDBPath("budgetctl")); got != c.want {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "sync")); err == nil {
		t.Error("looking up the path must not create folders")
	}
}
