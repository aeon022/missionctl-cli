package cmd

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type briefEvent struct {
	Title     string    `json:"title"`
	StartTime time.Time `json:"start_time"`
	AllDay    bool      `json:"all_day"`
}

type briefTask struct {
	Title   string     `json:"title"`
	List    string     `json:"list"`
	DueDate *time.Time `json:"due_date"`
}

type briefMail struct {
	Subject string    `json:"subject"`
	From    string    `json:"from"`
	Date    time.Time `json:"date"`
}

// briefData is what the briefing prints; a nil slice means "tool not
// available", an empty one "nothing there".
type briefData struct {
	Events  []briefEvent
	Tasks   []briefTask
	Unread  []briefMail
	Waiting []briefMail
	Habits  []string // still open today
	Open    []briefTask
}

const briefMax = 8

var briefingCmd = &cobra.Command{
	Use:   "briefing",
	Short: "Morning briefing: today's events, due tasks, unread and unanswered mail, open habits",
	Args:  cobra.NoArgs,
	RunE:  runBriefing,
}

func init() {
	f := briefingCmd.Flags()
	f.StringVar(&briefOut, "out", "", "Write the briefing to this Markdown file (e.g. in an Obsidian vault)")
	f.BoolVar(&briefNotify, "notify", false, "Post a macOS banner with the counts")
	f.StringVar(&briefInstall, "install", "", "Write a LaunchAgent that runs this daily at HH:MM with --notify (and --out, if given)")
	rootCmd.AddCommand(briefingCmd)
}

func gatherBriefing() briefData {
	var d briefData
	var ev struct {
		Data []briefEvent `json:"data"`
	}
	if runToolJSON("calctl", []string{"list", "--today", "--format", "json"}, &ev) {
		d.Events = append([]briefEvent{}, ev.Data...)
	}
	var ts struct {
		Data []briefTask `json:"data"`
	}
	if runToolJSON("taskctl", []string{"today", "--json"}, &ts) {
		d.Tasks = append([]briefTask{}, ts.Data...)
	}
	var open struct {
		Data []briefTask `json:"data"`
	}
	if runToolJSON("taskctl", []string{"list", "--json"}, &open) {
		d.Open = open.Data
	}
	var unread, waiting []briefMail
	if runToolJSON("mailctl", []string{"inbox", "--unread", "--count", "50", "--json"}, &unread) {
		d.Unread = append([]briefMail{}, unread...)
	}
	if runToolJSON("mailctl", []string{"pending", "--json"}, &waiting) {
		d.Waiting = append([]briefMail{}, waiting...)
	}
	var hb struct {
		Data []struct {
			Name         string `json:"name"`
			CheckedToday bool   `json:"checked_today"`
		} `json:"data"`
	}
	if runToolJSON("habctl", []string{"today", "--json"}, &hb) {
		d.Habits = []string{}
		for _, h := range hb.Data {
			if !h.CheckedToday {
				d.Habits = append(d.Habits, h.Name)
			}
		}
	}
	return d
}

func printBriefing(w io.Writer, d briefData, now time.Time) {
	section := func(title string, available bool, lines []string) {
		if !available {
			fmt.Fprintf(w, "\n%s: not available\n", title)
			return
		}
		fmt.Fprintf(w, "\n%s (%d)\n", title, len(lines))
		for i, l := range lines {
			if i == briefMax {
				fmt.Fprintf(w, "  … %d more\n", len(lines)-briefMax)
				break
			}
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
	mails := func(m []briefMail) (out []string) {
		for _, x := range m {
			name, _, _ := strings.Cut(x.From, " <")
			out = append(out, fmt.Sprintf("%s  %s — %s", x.Date.Format("02.01."), name, x.Subject))
		}
		return out
	}

	fmt.Fprintf(w, "Briefing %s\n", now.Format("Mon 02.01.2006"))
	var events, tasks []string
	for _, e := range d.Events {
		at := e.StartTime.Local().Format("15:04")
		if e.AllDay {
			at = "     "
		}
		events = append(events, at+"  "+e.Title)
	}
	today := now.Format("2006-01-02")
	for _, t := range d.Tasks {
		mark := "today  "
		if t.DueDate != nil && t.DueDate.Local().Format("2006-01-02") < today {
			mark = t.DueDate.Local().Format("02.01. ")
		}
		tasks = append(tasks, fmt.Sprintf("%s %s [%s]", mark, t.Title, t.List))
	}
	if dl := deadlines(d.Open, now); len(dl) > 0 {
		section("Deadlines in the next 14 days", true, dl)
	}
	section("Events today", d.Events != nil, events)
	section("Tasks due or overdue", d.Tasks != nil, tasks)
	section("Unread mail", d.Unread != nil, mails(d.Unread))
	section("Waiting for your reply", d.Waiting != nil, mails(d.Waiting))
	section("Habits still open", d.Habits != nil, d.Habits)
}
