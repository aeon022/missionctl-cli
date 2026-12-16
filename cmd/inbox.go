package cmd

// missionctl inbox books what the iPhone shortcuts drop into iCloud Drive/Shortcuts/missionctl/inbox/
// (the Shortcuts folder is the only one "Save File" can write to without a picker).
// The phone never touches a database: every entry is one JSON file, booked here through the
// tool's own CLI, then moved to done/ (or failed/ with a .error.txt). Health data is out of
// scope on purpose: there is no "medikament" kind, and the export never reads healthctl.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type inboxEntry struct {
	Art   string
	Zeit  time.Time
	Daten map[string]any
}

// inboxDir is the shared folder; MISSIONCTL_INBOX_DIR overrides it (tests, other cloud folders).
func inboxDir() string {
	if d := os.Getenv("MISSIONCTL_INBOX_DIR"); d != "" {
		return d
	}
	return expandHome("~/Library/Mobile Documents/iCloud~is~workflow~my~workflows/Documents/missionctl")
}

// ohneProjekt is the first pick in the shortcut's project list.
const ohneProjekt = "ohne Projekt"

var inboxRun = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// parseInboxEntry accepts {"art","zeit","daten":{…}} and the flat form the shortcuts write
// ({"art","zeit", …fields}); "zeit" may be RFC 3339 with or without seconds.
func parseInboxEntry(b []byte) (inboxEntry, error) {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return inboxEntry{}, fmt.Errorf("kein gültiges JSON: %w", err)
	}
	e := inboxEntry{Daten: map[string]any{}}
	e.Art, _ = m["art"].(string)
	z, _ := m["zeit"].(string)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, strings.TrimSpace(z), time.Local); err == nil {
			e.Zeit = t
			break
		}
	}
	if e.Zeit.IsZero() {
		return e, fmt.Errorf("zeit %q ist kein ISO-8601-Zeitpunkt", z)
	}
	if d, ok := m["daten"].(map[string]any); ok {
		e.Daten = d
	} else {
		for k, v := range m {
			if k != "art" && k != "zeit" && k != "v" {
				e.Daten[k] = v
			}
		}
	}
	return e, nil
}

func (e inboxEntry) str(k string) string {
	switch v := e.Daten[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// inboxCommand maps one entry to the tool call that books it.
func inboxCommand(e inboxEntry, dir string) (string, []string, error) {
	day := e.Zeit.Local().Format("2006-01-02")
	at := e.Zeit.Format(time.RFC3339)
	switch e.Art {
	case "ausgabe":
		amount, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimPrefix(e.str("betrag"), "-"), ",", "."), 64)
		if err != nil || amount <= 0 {
			return "", nil, fmt.Errorf("betrag %q ist keine positive Zahl", e.str("betrag"))
		}
		cat := e.str("kategorie")
		desc := e.str("notiz")
		if desc == "" {
			desc = cat
		}
		if desc == "" {
			desc = "Ausgabe (iPhone)"
		}
		args := []string{"add", desc}
		if cat != "" {
			args = append(args, "-c", cat)
		}
		return "budgetctl", append(args, "-d", day, "--", fmt.Sprintf("-%.2f", amount)), nil
	case "beleg":
		f := e.str("datei")
		if f == "" || f != filepath.Base(f) || strings.HasPrefix(f, ".") {
			return "", nil, fmt.Errorf("datei %q ist kein einfacher Dateiname", f)
		}
		return "receiptctl", []string{"add", filepath.Join(dir, "inbox", f)}, nil
	case "gewohnheit":
		n := e.str("name")
		if n == "" {
			return "", nil, errors.New("name der Gewohnheit fehlt")
		}
		return "habctl", []string{"check", n, "--date", day}, nil
	case "timer":
		switch e.str("aktion") {
		case "start":
			task := e.str("aufgabe")
			if task == "" {
				return "", nil, errors.New("aufgabe fehlt")
			}
			args := []string{"start", task}
			if p := e.str("projekt"); p != "" && p != ohneProjekt {
				args = append(args, "-p", p)
			}
			return "timectl", append(args, "--at", at), nil
		case "stop":
			return "timectl", []string{"stop", "--at", at}, nil
		}
		return "", nil, fmt.Errorf("timer-aktion %q unbekannt (start oder stop)", e.str("aktion"))
	}
	return "", nil, fmt.Errorf("art %q unbekannt (ausgabe, beleg, gewohnheit, timer)", e.Art)
}

// processInbox books every ready file once. Each file moves to inbox/.work/ before its tool
// runs, so a run that dies half-way never books it twice: a leftover in .work/ goes to failed/.
// ponytail: the lock is per Mac; two Macs running at the same second could both grab a file
// (iCloud has no atomic rename across devices). Add a per-device claim file if that ever happens.
func processInbox(dir string) (ok, failed, skipped int, err error) {
	in := filepath.Join(dir, "inbox")
	for _, d := range []string{"done", "failed", ".work"} {
		if err := os.MkdirAll(filepath.Join(in, d), 0o700); err != nil {
			return 0, 0, 0, err
		}
	}
	_, err = withFileLock(filepath.Join(in, ".inbox.lock"), false, func() {
		fail := func(path, why string) {
			base := strings.TrimSuffix(filepath.Base(path), ".json")
			_ = os.Rename(path, filepath.Join(in, "failed", filepath.Base(path)))
			_ = os.WriteFile(filepath.Join(in, "failed", base+".error.txt"), []byte(why+"\n"), 0o600)
			failed++
		}
		left, _ := filepath.Glob(filepath.Join(in, ".work", "*.json"))
		for _, p := range left {
			fail(p, "Ein früherer Lauf brach während der Verbuchung ab. Bitte prüfen, ob der Eintrag schon verbucht ist; nicht automatisch wiederholt.")
		}

		names, _ := os.ReadDir(in)
		sort.Slice(names, func(i, j int) bool { return names[i].Name() < names[j].Name() })
		for _, de := range names {
			n := de.Name()
			if strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".json.icloud") {
				skipped++ // not downloaded yet
				continue
			}
			if de.IsDir() || strings.HasPrefix(n, ".") || !strings.HasSuffix(n, ".json") {
				continue
			}
			path := filepath.Join(in, n)
			b, rerr := os.ReadFile(path)
			if rerr != nil {
				skipped++
				continue
			}
			e, perr := parseInboxEntry(b)
			if perr != nil {
				fail(path, perr.Error())
				continue
			}
			tool, args, cerr := inboxCommand(e, dir)
			if cerr != nil {
				fail(path, cerr.Error())
				continue
			}
			var photo string
			if e.Art == "beleg" {
				photo = args[len(args)-1]
				if _, serr := os.Stat(photo); serr != nil {
					skipped++ // photo still on its way through iCloud
					continue
				}
			}
			work := filepath.Join(in, ".work", n)
			if os.Rename(path, work) != nil {
				skipped++
				continue
			}
			out, rerr := inboxRun(tool, args...)
			if rerr != nil {
				fail(work, fmt.Sprintf("%s %s\n%v\n%s", tool, strings.Join(args, " "), rerr, strings.TrimSpace(string(out))))
				continue
			}
			_ = os.Rename(work, filepath.Join(in, "done", n))
			if photo != "" {
				_ = os.Rename(photo, filepath.Join(in, "done", filepath.Base(photo)))
			}
			ok++
		}
	})
	return ok, failed, skipped, err
}

var (
	inboxExportOnly bool
	inboxInstall    bool
)

var inboxCmd = &cobra.Command{
	Use:   "inbox",
	Short: "Book entries from the iPhone shortcuts (iCloud Drive/missionctl/inbox) and write the phone overview",
	Long: `Books every JSON file the missionctl shortcuts left in iCloud Drive/missionctl/inbox/
(expenses, receipts, habits, timers) through the tools' own commands, moves it to done/
(or failed/ with the reason), then writes uebersicht.html and listen.json for the phone.
Health data (healthctl) is never read or exported.

  missionctl inbox              book and export
  missionctl inbox --export     only refresh uebersicht.html and listen.json
  missionctl inbox --install    LaunchAgent that runs this when new files arrive`,
	Args: cobra.NoArgs,
	RunE: runInbox,
}

func init() {
	inboxCmd.Flags().BoolVar(&inboxExportOnly, "export", false, "only write uebersicht.html and listen.json")
	inboxCmd.Flags().BoolVar(&inboxInstall, "install", false, "write the LaunchAgent sh.missionctl.inbox")
	rootCmd.AddCommand(inboxCmd)
}

func runInbox(_ *cobra.Command, _ []string) error {
	dir := inboxDir()
	if inboxInstall {
		return installInboxAgent(dir)
	}
	if !inboxExportOnly {
		ok, failed, skipped, err := processInbox(dir)
		if err != nil {
			return err
		}
		fmt.Fprintf(cliOut, "inbox: %d verbucht, %d fehlgeschlagen, %d warten noch\n", ok, failed, skipped)
	}
	return writeExport(dir, time.Now())
}

func inboxAgentPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", "sh.missionctl.inbox.plist")
}

// inboxPlist runs missionctl inbox when the inbox folder changes, and every 10 minutes as a fallback.
func inboxPlist(self, dir, logDir string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>sh.missionctl.inbox</string>
<key>ProgramArguments</key><array><string>%s</string><string>inbox</string></array>
<key>EnvironmentVariables</key><dict><key>PATH</key><string>%s:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin</string></dict>
<key>WatchPaths</key><array><string>%s</string></array>
<key>StartInterval</key><integer>600</integer>
<key>RunAtLoad</key><true/>
<key>StandardOutPath</key><string>%s/inbox.log</string>
<key>StandardErrorPath</key><string>%s/inbox.log</string>
</dict></plist>
`, xmlText(self), xmlText(filepath.Dir(self)), xmlText(filepath.Join(dir, "inbox")), xmlText(logDir), xmlText(logDir))
}

func installInboxAgent(dir string) error {
	for _, d := range []string{"done", "failed"} {
		if err := os.MkdirAll(filepath.Join(dir, "inbox", d), 0o700); err != nil {
			return err
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	logDir := filepath.Join(os.Getenv("HOME"), "Library", "Logs", "missionctl")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(inboxAgentPath(), []byte(inboxPlist(self, dir, logDir)), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(cliOut, "LaunchAgent written:", inboxAgentPath())
	fmt.Fprintf(cliOut, "To activate:  launchctl bootout gui/%d %s 2>/dev/null; launchctl bootstrap gui/%d %s\n", os.Getuid(), inboxAgentPath(), os.Getuid(), inboxAgentPath())
	return nil
}

// inboxDoctorLine reports the iPhone inbox for missionctl doctor; empty when it is not set up.
func inboxDoctorLine(dir, checkMark, crossMark string) string {
	if _, err := os.Stat(filepath.Join(dir, "inbox")); err != nil {
		return ""
	}
	failed, _ := filepath.Glob(filepath.Join(dir, "inbox", "failed", "*.json"))
	if len(failed) > 0 {
		return fmt.Sprintf("  iPhone-Inbox %s  %d Eintrag/Einträge nicht verbucht — siehe %s", crossMark, len(failed), filepath.Join(dir, "inbox", "failed"))
	}
	return fmt.Sprintf("  iPhone-Inbox %s  nichts offen", checkMark)
}
