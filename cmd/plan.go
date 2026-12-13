package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/aeon022/missionctl-core/ai"
	"github.com/spf13/cobra"
)

// planContext is everything the planner knows about today, already reduced to
// plain lines so the prompt builder stays a pure function.
type planContext struct {
	Now       time.Time
	AllDay    []string
	Timed     []string // "09:30 Standup"
	Habits    []string // unchecked today: "Sport (streak 4)"
	OpenTasks []string
}

func gatherPlanContext(now time.Time) planContext {
	c := planContext{Now: now}
	allDay, timed := splitAgendaItems(buildAgendaItems(now))
	for _, it := range allDay {
		c.AllDay = append(c.AllDay, it.text)
	}
	for _, it := range timed {
		c.Timed = append(c.Timed, it.when.Format("15:04")+" "+it.text)
	}

	var habits struct {
		Data []struct {
			Name         string `json:"name"`
			CheckedToday bool   `json:"checked_today"`
			Streak       int    `json:"streak"`
		} `json:"data"`
	}
	if runToolJSON("habctl", []string{"today", "--json"}, &habits) {
		for _, h := range habits.Data {
			if !h.CheckedToday {
				c.Habits = append(c.Habits, fmt.Sprintf("%s (streak %d)", h.Name, h.Streak))
			}
		}
	}

	var tasks struct {
		Data []struct {
			Title string `json:"title"`
			List  string `json:"list"`
		} `json:"data"`
	}
	if runToolJSON("taskctl", []string{"list", "--json"}, &tasks) {
		for i, t := range tasks.Data {
			if i >= 15 {
				break
			}
			c.OpenTasks = append(c.OpenTasks, t.Title)
		}
	}
	return c
}

const planSystem = `You are a calm, practical day planner. Produce a realistic plan for the rest of today
from the user's data. Rules: respect fixed calendar events exactly; put focus work in the
free gaps between them; never schedule before "now"; keep it short (one line per block,
"HH:MM–HH:MM  what"); name the single most important thing first; if there are more tasks
than time, say which to drop or move. Habits not yet done today are small anchors — slot
them in, don't pile them at the end. No preamble, no motivational filler.`

// buildPlanPrompt turns the context into the user prompt. lang "" or "auto"
// answers in the language the items are written in.
func buildPlanPrompt(c planContext, lang string) (system, user string) {
	var b strings.Builder
	fmt.Fprintf(&b, "Now: %s\n\n", c.Now.Format("Monday 2006-01-02 15:04"))
	section := func(title string, lines []string) {
		fmt.Fprintf(&b, "%s:\n", title)
		if len(lines) == 0 {
			b.WriteString("  (none)\n\n")
			return
		}
		for _, l := range lines {
			b.WriteString("  - " + l + "\n")
		}
		b.WriteString("\n")
	}
	section("All-day / due today", c.AllDay)
	section("Calendar & scheduled (fixed)", c.Timed)
	section("Open tasks (unscheduled)", c.OpenTasks)
	section("Habits not done yet today", c.Habits)
	system = planSystem
	if lang != "" && lang != "auto" {
		system += "\nAnswer in " + lang + "."
	} else {
		system += "\nAnswer in the language the items are written in."
	}
	return system, b.String()
}

// reviewContext holds compact JSON snapshots from each tool for a weekly review.
type reviewContext struct {
	Now   time.Time
	Parts []reviewPart
}

type reviewPart struct{ Title, JSON string }

const reviewPartMax = 3500

func gatherReviewContext(now time.Time) reviewContext {
	c := reviewContext{Now: now}
	for _, src := range []struct {
		title, bin string
		args       []string
	}{
		{"Time tracked (last 7 days)", "timectl", []string{"log", "--json", "-d", "7"}},
		{"Tasks", "taskctl", []string{"week", "--json"}},
		{"Habits today / streaks", "habctl", []string{"today", "--json"}},
		{"Budget (current month)", "budgetctl", []string{"summary", "--json"}},
		{"Diary (recent entries)", "diaryctl", []string{"list", "--json", "--limit", "7"}},
	} {
		var v any
		if !runToolJSON(src.bin, src.args, &v) {
			continue
		}
		b, _ := json.Marshal(v)
		s := string(b)
		if len(s) > reviewPartMax {
			s = s[:reviewPartMax] + "…(truncated)"
		}
		c.Parts = append(c.Parts, reviewPart{src.title, s})
	}
	// Receipt counts only (no suppliers, no amounts). Health and investment data are NEVER sent to an AI provider.
	if r := gatherReceipts(); r != nil {
		b, _ := json.Marshal(r)
		c.Parts = append(c.Parts, reviewPart{"Receipts (counts only)", string(b)})
	}
	// Invoice counts only — no customers, no amounts.
	if i := gatherInvoices(); i != nil {
		b, _ := json.Marshal(struct {
			Open    int `json:"open"`
			Overdue int `json:"overdue"`
			Drafts  int `json:"drafts"`
		}{i.Open, i.Overdue, i.Drafts})
		c.Parts = append(c.Parts, reviewPart{"Invoices (counts only)", string(b)})
	}
	return c
}

const reviewSystem = `You write a short weekly review for one person from raw tool data. Structure:
1) What got done (tasks, time per project), 2) Habits & consistency, 3) Money in one line if
present, 4) Mood/themes from the diary if present, 5) Three concrete suggestions for next
week. Be specific with numbers from the data, never invent data that isn't there, and skip
any section whose data is missing. No preamble.`

func buildReviewPrompt(c reviewContext, lang string) (system, user string) {
	var b strings.Builder
	fmt.Fprintf(&b, "Week ending %s\n\n", c.Now.Format("Monday 2006-01-02"))
	if len(c.Parts) == 0 {
		b.WriteString("(no tool data available)\n")
	}
	for _, p := range c.Parts {
		fmt.Fprintf(&b, "## %s\n%s\n\n", p.Title, p.JSON)
	}
	system = reviewSystem
	if lang != "" && lang != "auto" {
		system += "\nAnswer in " + lang + "."
	} else {
		system += "\nAnswer in the language the data is written in."
	}
	return system, b.String()
}

// streamLLM runs the prompt through the suite's shared provider layer
// (MISSIONCTL_PROVIDER override, then ANTHROPIC/OPENAI/GEMINI keys, else
// local Ollama) and streams the answer to w.
func streamLLM(ctx context.Context, w io.Writer, system, user string) error {
	info, err := ai.Detect("MISSIONCTL")
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, dashMutedStyle.Render("via "+info.Display))
	_, err = ai.Call(ctx, info, system, user, func(chunk string) { fmt.Fprint(w, chunk) })
	fmt.Fprintln(w)
	return err
}

var planLang, reviewLang string
var planShowPrompt, reviewShowPrompt bool
var reviewPlain, reviewJSON, reviewMoney, reviewToNote bool
var reviewDays int

var planCmd = &cobra.Command{
	Use:   "plan",
	Short: "AI day plan from your calendar, open tasks and habits (prints, changes nothing)",
	RunE: func(_ *cobra.Command, _ []string) error {
		sys, user := buildPlanPrompt(gatherPlanContext(time.Now()), planLang)
		if planShowPrompt {
			fmt.Fprintln(cliOut, sys+"\n\n"+user)
			return nil
		}
		return streamLLM(context.Background(), cliOut, sys, user)
	},
}

var reviewCmd = &cobra.Command{
	Use:   "review",
	Short: "Weekly review across time, tasks, habits, budget and diary (AI, or --plain for local numbers only)",
	Long: `Weekly review across your tools.

By default an AI provider writes it from raw tool data (see --show-prompt for exactly what is sent).
--plain prints the same tools' numbers summed up locally: no AI, no network. --json implies --plain.
Health appears only as one aggregate percentage; money only with --money.`,
	RunE: func(_ *cobra.Command, _ []string) error {
		if reviewDays < 1 || reviewDays > 366 {
			return fmt.Errorf("--days must be between 1 and 366")
		}
		if reviewToNote && (reviewJSON || reviewShowPrompt) {
			return fmt.Errorf("--to-note works with the AI review or --plain, not with --json or --show-prompt")
		}
		var buf bytes.Buffer
		var out io.Writer = cliOut
		if reviewToNote {
			out = io.MultiWriter(cliOut, &buf)
		}
		if reviewPlain || reviewJSON {
			s := gatherWeek(time.Now(), reviewDays, reviewMoney)
			if reviewJSON {
				return renderWeekJSON(cliOut, s)
			}
			renderWeek(out, s)
			if reviewToNote {
				return saveReviewNote(time.Now(), "```\n"+strings.Trim(buf.String(), "\n")+"\n```\n")
			}
			return nil
		}
		sys, user := buildReviewPrompt(gatherReviewContext(time.Now()), reviewLang)
		if reviewShowPrompt {
			fmt.Fprintln(cliOut, sys+"\n\n"+user)
			return nil
		}
		if err := streamLLM(context.Background(), out, sys, user); err != nil {
			return err
		}
		if reviewToNote {
			return saveReviewNote(time.Now(), buf.String())
		}
		return nil
	},
}

func init() {
	planCmd.Flags().StringVar(&planLang, "lang", "auto", "Answer language (auto = language of your data)")
	planCmd.Flags().BoolVar(&planShowPrompt, "show-prompt", false, "Print the prompt instead of calling the AI (see exactly what would be sent)")
	reviewCmd.Flags().StringVar(&reviewLang, "lang", "auto", "Answer language (auto = language of your data)")
	reviewCmd.Flags().BoolVar(&reviewShowPrompt, "show-prompt", false, "Print the prompt instead of calling the AI")
	reviewCmd.Flags().BoolVar(&reviewPlain, "plain", false, "Local numbers only: no AI, no network")
	reviewCmd.Flags().BoolVar(&reviewJSON, "json", false, "Same numbers as JSON (implies --plain)")
	reviewCmd.Flags().BoolVar(&reviewMoney, "money", false, "Include income, spending and net worth (--plain/--json)")
	reviewCmd.Flags().IntVar(&reviewDays, "days", 7, "Days to cover (--plain/--json)")
	reviewCmd.Flags().BoolVar(&reviewToNote, "to-note", false, "Also save the review as a note via notectl (\"Review 2026-W50\", tag review)")
	rootCmd.AddCommand(planCmd, reviewCmd)
}

// reviewNoteTitle names the note after the ISO week, so a second run the same week is easy to spot.
func reviewNoteTitle(now time.Time) string {
	y, w := now.ISOWeek()
	return fmt.Sprintf("Review %d-W%02d", y, w)
}

// saveReviewNote hands the review to notectl, which writes it to the configured source (Obsidian or Apple Notes).
func saveReviewNote(now time.Time, body string) error {
	if !onPath("notectl") {
		return fmt.Errorf("--to-note needs notectl on PATH")
	}
	title := reviewNoteTitle(now)
	cmd := exec.Command("notectl", "write", title, "--tags", "review")
	cmd.Stdin = strings.NewReader(body)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("notectl write: %v: %s", err, strings.TrimSpace(string(b)))
	}
	fmt.Fprintln(os.Stderr, dashMutedStyle.Render("saved as note “"+title+"”"))
	return nil
}
