package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// The dashboard's health line: things that quietly go wrong and are cheap to notice —
// a tool that pulls from an external source has not synced for days, an Instagram token
// is about to expire. Silence means everything is fine.

const staleSyncAfter = 36 * time.Hour

// staleSyncIssues lists the syncing tools (taskctl, calctl, notectl, mailctl) shown on the dashboard
// whose database has not been written for staleSyncAfter. Tools without a database yet are not listed.
func staleSyncIssues(tools []string, mtime func(tool string) (time.Time, bool), now time.Time) []string {
	var out []string
	for _, t := range tools {
		ts, ok := mtime(t)
		if !ok {
			continue
		}
		if d := now.Sub(ts); d > staleSyncAfter {
			out = append(out, fmt.Sprintf("%s not synced for %s", t, ago(d)))
		}
	}
	return out
}

// conflictCopyIssues reports sync-conflict copies of a tool's database (Dropbox "conflicted copy", Dutch/German
// variants like "in Konflikt stehende Kopie"). They appear when two computers write the same SQLite file and
// are a sign that the real database may be at risk. Only *.db files next to the tool's own database count.
func conflictCopyIssues(tools []string, dbPath func(tool string) string) []string {
	var out []string
	for _, t := range tools {
		path := dbPath(t)
		entries, err := os.ReadDir(filepath.Dir(path))
		if err != nil {
			continue
		}
		n := 0
		for _, e := range entries {
			name := strings.ToLower(e.Name())
			if e.Name() == filepath.Base(path) || !strings.HasSuffix(name, ".db") {
				continue
			}
			if strings.Contains(name, "conflict") || strings.Contains(name, "konflikt") {
				n++
			}
		}
		if n > 0 {
			out = append(out, fmt.Sprintf("%s: %d sync-conflict copies of the database (only one computer should write it at a time)", t, n))
		}
	}
	return out
}

// igTokenIssues reads token_issued of the Instagram-Login token from postctl config files (profile → path).
// Tokens last 60 days and the scheduler refreshes them from day 30, so beyond 45 days something is wrong.
func igTokenIssues(cfgs map[string]string, now time.Time) []string {
	var out []string
	for profile, path := range cfgs {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var c struct {
			Instagram struct {
				API         string `yaml:"api"`
				TokenIssued string `yaml:"token_issued"`
			} `yaml:"instagram"`
		}
		if yaml.Unmarshal(b, &c) != nil || c.Instagram.API != "instagram" || c.Instagram.TokenIssued == "" {
			continue
		}
		t, err := time.ParseInLocation("2006-01-02", c.Instagram.TokenIssued, time.Local)
		if err != nil {
			continue
		}
		age := int(now.Sub(t).Hours() / 24)
		name := "postctl"
		if profile != "" {
			name += " " + profile
		}
		switch {
		case age >= 60:
			out = append(out, fmt.Sprintf("%s: Instagram token expired", name))
		case age > 45:
			out = append(out, fmt.Sprintf("%s: Instagram token expires in %d days (is the scheduler running?)", name, 60-age))
		}
	}
	return out
}

// slowMailIssues flags a mailctl sync that took long: without Full Disk Access it cannot read
// Mail.app's Envelope Index and falls back to AppleScript (~80 s instead of < 1 s).
func slowMailIssues(status map[string]syncResult) []string {
	if r, ok := status["mailctl"]; ok && r.OK && r.Secs > 20 {
		return []string{fmt.Sprintf("mailctl sync slow (%.0fs): give missionctl Full Disk Access", r.Secs)}
	}
	return nil
}

// parseEtime reads ps's elapsed time "[[dd-]hh:]mm:ss".
func parseEtime(s string) (time.Duration, bool) {
	days := 0
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, false
		}
		days, s = n, rest
	}
	secs := 0
	for _, f := range strings.Split(s, ":") {
		n, err := strconv.Atoi(f)
		if err != nil {
			return 0, false
		}
		secs = secs*60 + n
	}
	return time.Duration(days)*24*time.Hour + time.Duration(secs)*time.Second, true
}

// staleProcessIssues lists running suite tools (dashboards, MCP servers) whose binary was rebuilt after they
// started: they keep running the old code until restarted. ps lines are "PID PPID ETIME ARGS"
// (ps -axo pid=,ppid=,etime=,args=); the parent is named so you know what to restart.
func staleProcessIssues(psLines []string, binTime func(arg0 string) (time.Time, bool), now time.Time) []string {
	type proc struct {
		ppid, etime string
		args        []string
	}
	procs := map[string]proc{}
	var order []string
	for _, l := range psLines {
		f := strings.Fields(l)
		if len(f) < 4 {
			continue
		}
		procs[f[0]] = proc{f[1], f[2], f[3:]}
		order = append(order, f[0])
	}
	var out []string
	seen := map[string]bool{}
	for _, pid := range order {
		p := procs[pid]
		if !strings.HasSuffix(filepath.Base(p.args[0]), "ctl") {
			continue
		}
		el, ok := parseEtime(p.etime)
		if !ok {
			continue
		}
		bt, ok := binTime(p.args[0])
		if !ok || !bt.After(now.Add(-el).Add(time.Minute)) {
			continue
		}
		name := filepath.Base(p.args[0])
		if len(p.args) > 1 {
			name += " " + p.args[1]
		}
		if parent, ok := procs[p.ppid]; ok && p.ppid != "1" { // launchd says nothing
			name += " in " + parentLabel(parent.args)
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name+" runs an old build (restart it)")
		}
	}
	return out
}

// parentLabel names the program that started a tool: "agy", "claude eb1ffb67" (session of --resume), …
func parentLabel(args []string) string {
	label := filepath.Base(args[0])
	for i, a := range args[:len(args)-1] {
		if a == "--resume" {
			id := args[i+1]
			if len(id) > 8 {
				id = id[:8]
			}
			label += " " + id
		}
	}
	return label
}

func runningStaleProcesses(now time.Time) []string {
	b, err := exec.Command("ps", "-axo", "pid=,ppid=,etime=,args=").Output()
	if err != nil {
		return nil
	}
	return staleProcessIssues(strings.Split(string(b), "\n"), func(arg0 string) (time.Time, bool) {
		path := arg0
		if !filepath.IsAbs(path) {
			p, err := exec.LookPath(path)
			if err != nil {
				return time.Time{}, false
			}
			path = p
		}
		info, err := os.Stat(path)
		if err != nil {
			return time.Time{}, false
		}
		return info.ModTime(), true
	}, now)
}

// healthIssues gathers everything for the dashboard line.
func healthIssues(now time.Time) []string {
	var visible, out []string
	for _, c := range dashboardCards {
		for _, s := range syncableTools {
			if c.tool == s {
				visible = append(visible, s)
			}
		}
	}
	status := loadSyncStatus()
	for _, t := range visible {
		if r, ok := status[t]; ok && !r.OK {
			out = append(out, fmt.Sprintf("%s sync failed: %s", t, r.Err))
		}
	}
	out = append(out, slowMailIssues(status)...)
	out = append(out, runningStaleProcesses(now)...)
	out = append(out, staleSyncIssues(visible, func(tool string) (time.Time, bool) {
		if r, ok := status[tool]; ok && !r.LastOK.IsZero() {
			return r.LastOK, true // the real last successful sync, not just the last DB write
		}
		info, err := os.Stat(expandHome(resolvedToolDBPath(tool)))
		if err != nil {
			return time.Time{}, false
		}
		return info.ModTime(), true
	}, now)...)
	out = append(out, conflictCopyIssues(toolDBOrder, func(tool string) string { return expandHome(resolvedToolDBPath(tool)) })...)
	cfgs := map[string]string{}
	if home, err := os.UserHomeDir(); err == nil {
		cfgs[""] = filepath.Join(home, ".config", "postctl", "config.yaml")
		entries, _ := os.ReadDir(filepath.Join(home, ".config", "postctl", "profiles"))
		for _, e := range entries {
			if e.IsDir() {
				cfgs[e.Name()] = filepath.Join(home, ".config", "postctl", "profiles", e.Name(), "config.yaml")
			}
		}
	}
	return append(out, igTokenIssues(cfgs, now)...)
}

// healthLine renders the issues on one line, or "" when all is well.
func healthLine(issues []string) string {
	if len(issues) == 0 {
		return ""
	}
	return "⚠ " + strings.Join(issues, " · ")
}
