package cmd

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var (
	briefOut, briefInstall string
	briefNotify            bool
)

var deadlineWord = regexp.MustCompile(`(?i)frist|deadline|abgabe|einreich`)
var fristDate = regexp.MustCompile(`(?i)(?:frist|deadline)\D{0,6}(\d{1,2}\.\s?\d{1,2}\.(?:\d{4}|\d{2})?)`)

type deadline struct {
	Days  int    `json:"days"`
	Title string `json:"title"`
}

// deadlines lists open tasks that name a deadline within 14 days. A date after
// "Frist" in the title wins over the task's own due date, which is often the
// day to start.
func upcoming(open []briefTask, now time.Time) []deadline {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	var found []deadline
	for _, t := range open {
		if !deadlineWord.MatchString(t.Title) {
			continue
		}
		var when time.Time
		if m := fristDate.FindStringSubmatch(t.Title); m != nil {
			if d := mentionedDates(m[1], now); len(d) > 0 {
				when = d[0]
			}
		}
		if when.IsZero() && t.DueDate != nil {
			y, mo, da := t.DueDate.Local().Date()
			when = time.Date(y, mo, da, 0, 0, 0, 0, time.Local)
		}
		if when.IsZero() {
			continue
		}
		days := int(math.Round(when.Sub(today).Hours() / 24))
		if days >= 0 && days <= 14 {
			found = append(found, deadline{days, t.Title})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].Days < found[j].Days })
	return found
}

func deadlines(open []briefTask, now time.Time) []string {
	var out []string
	for _, f := range upcoming(open, now) {
		mark := " "
		if f.Days <= 2 || f.Days == 7 || f.Days == 14 {
			mark = "!"
		}
		out = append(out, fmt.Sprintf("%s %2d days  %s", mark, f.Days, f.Title))
	}
	return out
}

const briefMarker = "<!-- missionctl briefing: generated, will be overwritten -->"

// writeBriefing never overwrites a file it did not generate itself.
func writeBriefing(path, text string) error {
	path = expandHome(path)
	if old, err := os.ReadFile(path); err == nil && !strings.HasPrefix(string(old), briefMarker) {
		return fmt.Errorf("%s exists and is not a generated briefing, not overwriting", path)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	// a fenced block, so mail subjects cannot turn into links or images
	fence := "~~~~~~"
	return os.WriteFile(path, []byte(briefMarker+"\n\n"+fence+"\n"+strings.ReplaceAll(text, fence, "")+fence+"\n"), 0o600)
}

func briefAgentPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", "sh.missionctl.briefing.plist")
}

func briefPlist(self, out string, hour, minute int, logDir string) string {
	args := []string{self, "briefing", "--notify"}
	if out != "" {
		args = append(args, "--out", out)
	}
	var a strings.Builder
	for _, s := range args {
		a.WriteString("<string>" + xmlText(s) + "</string>")
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>sh.missionctl.briefing</string>
<key>ProgramArguments</key><array>%s</array>
<key>EnvironmentVariables</key><dict><key>PATH</key><string>%s:/usr/bin:/bin:/usr/sbin</string></dict>
<key>StartCalendarInterval</key><dict><key>Hour</key><integer>%d</integer><key>Minute</key><integer>%d</integer></dict>
<key>StandardOutPath</key><string>%s/briefing.log</string>
<key>StandardErrorPath</key><string>%s/briefing.log</string>
</dict></plist>
`, a.String(), xmlText(filepath.Dir(self)), hour, minute, xmlText(logDir), xmlText(logDir))
}

func runBriefing(_ *cobra.Command, _ []string) error {
	if briefInstall != "" {
		at, err := time.Parse("15:04", briefInstall)
		if err != nil {
			return fmt.Errorf("--install wants HH:MM, got %q", briefInstall)
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		logDir := filepath.Join(os.Getenv("HOME"), "Library", "Logs", "missionctl")
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			return err
		}
		out := ""
		if briefOut != "" {
			out = expandHome(briefOut)
		}
		if err := os.WriteFile(briefAgentPath(), []byte(briefPlist(self, out, at.Hour(), at.Minute(), logDir)), 0o644); err != nil {
			return err
		}
		fmt.Fprintln(cliOut, "LaunchAgent written:", briefAgentPath())
		fmt.Fprintln(cliOut, "To activate:  launchctl load", briefAgentPath())
		return nil
	}

	d, now := gatherBriefing(), time.Now()
	var b bytes.Buffer
	printBriefing(&b, d, now)
	fmt.Fprint(cliOut, b.String())
	if briefOut != "" {
		if err := writeBriefing(briefOut, b.String()); err != nil {
			return err
		}
	}
	if briefNotify {
		return postBanner(notification{Title: "Briefing", Body: fmt.Sprintf("%d events · %d tasks due · %d waiting · %d deadlines",
			len(d.Events), len(d.Tasks), len(d.Waiting), len(deadlines(d.Open, now)))})
	}
	return nil
}
