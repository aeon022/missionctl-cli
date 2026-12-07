package cmd

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var (
	mtList, mtDue, mtCal string
	mtPick               int
	mtDraft, mtDry       bool
)

var mailtaskCmd = &cobra.Command{
	Use:   "mailtask <search>",
	Short: "Turn an email into a reply task, with a calendar check for the dates it mentions",
	Example: `  missionctl mailtask "Raummiete" --dry-run
  missionctl mailtask "Raummiete 09.01" --cal Veranstaltungen --draft`,
	Args: cobra.ExactArgs(1),
	RunE: runMailtask,
}

func init() {
	f := mailtaskCmd.Flags()
	f.StringVar(&mtList, "list", "", "Reminder list (default: taskctl's default)")
	f.StringVar(&mtDue, "due", "", "Due date YYYY-MM-DD (default: in 2 days)")
	f.StringVar(&mtCal, "cal", "", "Only check this calendar for collisions")
	f.IntVar(&mtPick, "pick", 1, "Which search hit to use (1 = newest)")
	f.BoolVar(&mtDraft, "draft", false, "Also save a reply draft (never sends)")
	f.BoolVar(&mtDry, "dry-run", false, "Show what would be created")
	rootCmd.AddCommand(mailtaskCmd)
}

var dateRe = regexp.MustCompile(`\b(\d{1,2})\.\s?(\d{1,2})\.(\d{4}|\d{2})?`)

// mentionedDates returns upcoming German-style dates (9.1., 09.01.2027) in
// text. Without a year it is the next such day after now.
func mentionedDates(text string, now time.Time) []time.Time {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	seen := map[time.Time]bool{}
	var out []time.Time
	for _, m := range dateRe.FindAllStringSubmatch(text, -1) {
		day, _ := strconv.Atoi(m[1])
		month, _ := strconv.Atoi(m[2])
		year := now.Year()
		if m[3] != "" {
			year, _ = strconv.Atoi(m[3])
			if year < 100 {
				year += 2000
			}
		}
		d := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.Local)
		if d.Day() != day || int(d.Month()) != month {
			continue
		}
		if m[3] == "" && d.Before(today) {
			d = d.AddDate(1, 0, 0)
		}
		if !d.Before(today) && !seen[d] && len(out) < 5 {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// replyBody never names other events: the draft goes to an outside person.
func replyBody(name string, dates []time.Time, busy map[time.Time][]string) string {
	var b strings.Builder
	b.WriteString("Hallo " + name + ",\n\nvielen Dank für die Nachricht.\n\n")
	for _, d := range dates {
		if len(busy[d]) == 0 {
			fmt.Fprintf(&b, "Der %s ist bei uns derzeit frei.\n", d.Format("02.01.2006"))
		} else {
			fmt.Fprintf(&b, "Am %s ist bei uns leider schon etwas eingetragen.\n", d.Format("02.01.2006"))
		}
	}
	b.WriteString("\nLiebe Grüße\n")
	return b.String()
}

func runMailtask(_ *cobra.Command, args []string) error {
	var hits []struct {
		briefMail
		Body string `json:"body"`
	}
	if !runToolJSON("mailctl", []string{"search", args[0], "--count", "10", "--json"}, &hits) || len(hits) == 0 {
		return fmt.Errorf("no mail found for %q", args[0])
	}
	if mtPick < 1 || mtPick > len(hits) {
		return fmt.Errorf("--pick must be between 1 and %d", len(hits))
	}
	m := hits[mtPick-1]
	for i, h := range hits {
		mark := " "
		if i == mtPick-1 {
			mark = "▶"
		}
		fmt.Fprintf(cliOut, "%s %d. %s  %s — %s\n", mark, i+1, h.Date.Format("02.01."), h.From, h.Subject)
	}

	// search results carry no body; the inbox cache does
	body := m.Body
	if body == "" {
		var inbox []struct {
			Subject string `json:"subject"`
			Body    string `json:"body"`
		}
		if runToolJSON("mailctl", []string{"inbox", "--count", "500", "--json"}, &inbox) {
			for _, x := range inbox {
				if x.Subject == m.Subject {
					body = x.Body
					break
				}
			}
		}
	}
	if len(body) > 2000 { // later parts are signatures and quoted history
		body = body[:2000]
	}

	now := time.Now()
	dates := mentionedDates(m.Subject+"\n"+body, now)
	busy := map[time.Time][]string{}
	notes := []string{"Von: " + m.From, "Mail vom " + m.Date.Format("02.01.2006") + ": " + m.Subject}
	for _, d := range dates {
		iso := d.Format("2006-01-02")
		out, err := exec.Command("calctl", "list", "--from", iso, "--to", iso, "--format", "json").Output()
		var ev struct {
			Data []struct {
				Title    string `json:"title"`
				Calendar string `json:"calendar"`
			} `json:"data"`
		}
		if err != nil || json.Unmarshal(out, &ev) != nil {
			return fmt.Errorf("calendar check for %s failed (is calctl installed and synced?)", iso)
		}
		for _, e := range ev.Data {
			if (mtCal == "" && !strings.Contains(e.Calendar, "Feiertage")) || e.Calendar == mtCal {
				busy[d] = append(busy[d], e.Title)
			}
		}
		state := "frei"
		if len(busy[d]) > 0 {
			state = "belegt: " + strings.Join(busy[d], ", ")
		}
		notes = append(notes, d.Format("02.01.2006")+" — "+state)
	}

	addr, err := mail.ParseAddress(m.From)
	if err != nil {
		addr = &mail.Address{Address: strings.Trim(m.From, "<> ")}
	}
	name, _, _ := strings.Cut(addr.Name, " ")
	if mtDue == "" {
		mtDue = now.AddDate(0, 0, 2).Format("2006-01-02")
	}
	title := "Antworten: " + m.Subject
	if addr.Name != "" {
		title += " (" + addr.Name + ")"
	}
	fmt.Fprintf(cliOut, "\nTask: %s\nDue:  %s\n%s\n", title, mtDue, strings.Join(notes, "\n"))
	if mtDry {
		return nil
	}

	taskArgs := []string{"add", title, "--due", mtDue, "--notes", strings.Join(notes, "\n")}
	if mtList != "" {
		taskArgs = append(taskArgs, "--list", mtList)
	}
	if out, err := exec.Command("taskctl", taskArgs...).CombinedOutput(); err != nil {
		return fmt.Errorf("taskctl: %s", firstLine(string(out)))
	}
	fmt.Fprintln(cliOut, "✓ task created")

	if !mtDraft {
		return nil
	}
	if !strings.Contains(addr.Address, "@") || strings.ContainsAny(addr.Address, "\"\n,[] ") {
		return fmt.Errorf("no usable sender address in %q, draft skipped", m.From)
	}
	// %q yields valid YAML double-quoted scalars; subject and sender are untrusted.
	md := fmt.Sprintf("---\nto: [%q]\nsubject: %q\n---\n%s", addr.Address, "Re: "+m.Subject, replyBody(name, dates, busy))
	tmp, err := os.CreateTemp("", "mailtask-*.md")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(md); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if out, err := exec.Command("mailctl", "draft", tmp.Name()).CombinedOutput(); err != nil {
		return fmt.Errorf("mailctl draft: %s", firstLine(string(out)))
	}
	fmt.Fprintln(cliOut, "✓ reply draft saved — review before sending")
	return nil
}
