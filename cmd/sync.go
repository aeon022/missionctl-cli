package cmd

// missionctl sync is the one place that runs the syncing tools and records the outcome.
// The LaunchAgent, the dashboard and the Obsidian plugin all go through syncOne, so:
//   - a caller that finds a tool's sync already running waits for it and takes its result
//     instead of starting a second one (two mailctl syncs at once took 80 s each and tripped
//     Obsidian's timeout),
//   - every caller reads the same result, error text included, from sync-status.json.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

type syncResult struct {
	At     time.Time `json:"at"` // when the last attempt started
	OK     bool      `json:"ok"` // outcome of the last attempt
	Err    string    `json:"err,omitempty"`
	Secs   float64   `json:"secs"`
	LastOK time.Time `json:"last_ok"` // last successful sync; drives the "not synced for" warning
}

// syncStateDir is a variable so tests can point it at a temp dir.
var syncStateDir = func() string { return expandHome("~/.local/share/missionctl") }

func syncStatusPath() string { return filepath.Join(syncStateDir(), "sync-status.json") }

// withFileLock runs fn holding an exclusive flock on path. With wait=false it returns
// (false, nil) instead of blocking when someone else holds the lock.
func withFileLock(path string, wait bool, fn func()) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false, err
	}
	defer f.Close()
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return false, nil
		}
		return false, err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	fn()
	return true, nil
}

func loadSyncStatus() map[string]syncResult {
	m := map[string]syncResult{}
	if b, err := os.ReadFile(syncStatusPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// recordSync merges one tool's result into the status file (read-modify-write under its own lock,
// so parallel tool syncs don't overwrite each other's entries).
func recordSync(tool string, r syncResult) {
	_, _ = withFileLock(syncStatusPath()+".lock", true, func() {
		m := loadSyncStatus()
		if !r.OK {
			r.LastOK = m[tool].LastOK
		}
		m[tool] = r
		b, _ := json.MarshalIndent(m, "", "  ")
		tmp := syncStatusPath() + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, syncStatusPath())
		}
	})
}

// lastLine is the last non-empty line of a tool's output: usually the reason it failed.
// lastLine picks the error to log from a tool's output: cobra's "Error: …"
// line if there is one (cobra prints the usage text after it), else the last line.
func lastLine(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, l := range lines {
		if strings.HasPrefix(l, "Error: ") {
			return strings.TrimSpace(l)
		}
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

// syncRun is the actual tool call; a variable so tests can fake it.
var syncRun = func(tool string) ([]byte, error) { return exec.Command(tool, "sync").CombinedOutput() }

// syncOne syncs one tool unless its last successful sync is newer than maxAge (0 = always).
// If another process is already syncing it, waits for that run and returns its result.
func syncOne(tool string, maxAge time.Duration) error {
	if maxAge > 0 {
		if r, ok := loadSyncStatus()[tool]; ok && r.OK && time.Since(r.LastOK) < maxAge {
			return nil
		}
	}
	var runErr error
	ran, err := withFileLock(filepath.Join(syncStateDir(), "sync-"+tool+".lock"), false, func() {
		start := time.Now()
		out, err := syncRun(tool)
		r := syncResult{At: start, OK: err == nil, Secs: float64(time.Since(start).Milliseconds()) / 1000}
		if err != nil {
			if l := lastLine(out); l != "" {
				err = errors.New(l)
			}
			r.Err = err.Error()
		} else {
			r.LastOK = start
		}
		recordSync(tool, r)
		runErr = err
	})
	if err != nil {
		return err
	}
	if ran {
		return runErr
	}
	// someone else is syncing this tool: wait for them, then report their outcome
	if _, err := withFileLock(filepath.Join(syncStateDir(), "sync-"+tool+".lock"), true, func() {}); err != nil {
		return err
	}
	if r := loadSyncStatus()[tool]; !r.OK && r.Err != "" {
		return errors.New(r.Err)
	}
	return nil
}

var syncMaxAge time.Duration

var syncCmd = &cobra.Command{
	Use:           "sync [tool...]",
	SilenceUsage:  true,
	SilenceErrors: true, // main prints it once
	Short:         "Sync taskctl, calctl, notectl and mailctl (in parallel) and record the result",
	Long: "Runs each tool's own sync in parallel and writes the outcome to ~/.local/share/missionctl/sync-status.json.\n" +
		"A tool already being synced by another caller is not synced twice: this run waits for that one.",
	RunE: func(_ *cobra.Command, args []string) error {
		tools := args
		if len(tools) == 0 {
			tools = syncableTools
		}
		errs := make([]error, len(tools))
		var wg sync.WaitGroup
		for i, t := range tools {
			wg.Add(1)
			go func() { defer wg.Done(); errs[i] = syncOne(t, syncMaxAge) }()
		}
		wg.Wait()
		var failed []string
		for i, t := range tools {
			if errs[i] != nil {
				failed = append(failed, t+": "+errs[i].Error())
			} else {
				fmt.Fprintf(cliOut, "%s %s ✓\n", time.Now().Format("2006-01-02 15:04:05"), t)
			}
		}
		if len(failed) > 0 {
			// one line on stderr, the form the Obsidian plugin shows as is
			return errors.New(strings.Join(failed, " · "))
		}
		return nil
	},
}

func init() {
	syncCmd.Flags().DurationVar(&syncMaxAge, "max-age", 0, "skip tools whose last successful sync is newer than this (e.g. 5m)")
	rootCmd.AddCommand(syncCmd)
}
