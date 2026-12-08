package cmd

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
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
	mtOpen, mtHold       bool
	mtAccount, mtFrom    string
)

var mailtaskCmd = &cobra.Command{
	Use:   "mailtask <search>",
	Short: "Turn an email into a reply task, with a calendar check for the dates it mentions",
	Example: `  missionctl mailtask "Raummiete" --dry-run
  missionctl mailtask "Raummiete" --open --cal Veranstaltungen --draft --dry-run`,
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
	f.BoolVar(&mtOpen, "open", false, "All unanswered mails whose subject matches, not just one")
	f.BoolVar(&mtHold, "hold", false, "Enter a '❓ ANFRAGE' all-day event for each free date (needs --cal)")
	f.StringVar(&mtAccount, "account", "", "Mail account for the reply draft")
	f.StringVar(&mtFrom, "from", "", "Only mails from this address")
	rootCmd.AddCommand(mailtaskCmd)
}

var dateRe = regexp.MustCompile(`\b(\d{1,2})\.\s?(\d{1,2})\.(\d{4}|\d{2})?`)

// listRe matches days that share the month of the date after them: "10. oder 11.12.", "3./4.5.".
// The leading group keeps the month of "9.1. oder 16.1." from being read as a day.
var listRe = regexp.MustCompile(`(^|[^\d.])((?:\d{1,2}\.\s?(?:oder|od\.|und|u\.|bzw\.|bis|/|,|\+|&|-|–)\s?)+)\d{1,2}\.\s?(\d{1,2})\.(\d{4}|\d{2})?`)
var dayRe = regexp.MustCompile(`\d{1,2}`)

// spreadDays writes the shared month (and year) onto each listed day.
func spreadDays(text string) string {
	return listRe.ReplaceAllStringFunc(text, func(s string) string {
		m := listRe.FindStringSubmatch(s)
		var days []string
		for _, d := range dayRe.FindAllString(m[2], -1) {
			days = append(days, d+"."+m[3]+"."+m[4])
		}
		return m[1] + strings.Join(days, " ") + " " + s[len(m[1])+len(m[2]):]
	})
}

// mentionedDates returns upcoming German-style dates (9.1., 09.01.2027) in
// text. Without a year it is the next such day after now.
func mentionedDates(text string, now time.Time) []time.Time {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	seen := map[time.Time]bool{}
	var out []time.Time
	for _, m := range dateRe.FindAllStringSubmatch(spreadDays(text), -1) {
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

type mailHit struct {
	briefMail
	Body string `json:"body"`
}

// replyTemplate returns the first ~/.config/missionctl/templates/<word>.md whose
// name occurs in the subject, e.g. raummiete.md.
func replyTemplate(subject string) string {
	files, _ := filepath.Glob(expandHome("~/.config/missionctl/templates/*.md"))
	for _, f := range files {
		word := strings.ToLower(strings.TrimSuffix(filepath.Base(f), ".md"))
		if strings.Contains(strings.ToLower(subject), word) {
			if b, err := os.ReadFile(f); err == nil {
				return string(b)
			}
		}
	}
	return ""
}

func fillTemplate(tpl, name string, dates []time.Time, busy map[time.Time][]string) string {
	var lines []string
	for _, d := range dates {
		state := "ist bei uns derzeit noch frei."
		if len(busy[d]) > 0 {
			state = "ist leider schon vergeben."
		}
		lines = append(lines, "Der "+d.Format("02.01.2006")+" "+state)
	}
	if name == "" {
		name = "zusammen"
	}
	return strings.NewReplacer("{name}", name, "{termine}", strings.Join(lines, "\n")).Replace(tpl)
}

func runMailtask(_ *cobra.Command, args []string) error {
	if mtHold && mtCal == "" {
		return fmt.Errorf("--hold needs --cal")
	}
	var existing struct {
		Data []briefTask `json:"data"`
	}
	if !runToolJSON("taskctl", []string{"list", "--json"}, &existing) {
		return fmt.Errorf("taskctl list failed")
	}
	have := map[string]bool{}
	for _, t := range existing.Data {
		have[t.Title] = true
	}

	var hits []mailHit
	if mtOpen {
		var waiting []mailHit
		if !runToolJSON("mailctl", []string{"pending", "--days", "0", "--json"}, &waiting) {
			return fmt.Errorf("mailctl pending failed")
		}
		q := strings.ToLower(args[0])
		for _, w := range waiting {
			if strings.Contains(strings.ToLower(w.Subject), q) {
				hits = append(hits, w)
			}
		}
		if len(hits) == 0 {
			fmt.Fprintf(cliOut, "No unanswered mail matches %q.\n", args[0])
			return nil
		}
	} else {
		if !runToolJSON("mailctl", []string{"search", "--count", "10", "--json", "--", args[0]}, &hits) || len(hits) == 0 {
			return fmt.Errorf("no mail found for %q", args[0])
		}
		if mtPick < 1 || mtPick > len(hits) {
			return fmt.Errorf("--pick must be between 1 and %d", len(hits))
		}
		for i, h := range hits {
			mark := " "
			if i == mtPick-1 {
				mark = "▶"
			}
			fmt.Fprintf(cliOut, "%s %d. %s  %s — %s\n", mark, i+1, h.Date.Format("02.01."), h.From, h.Subject)
		}
		hits = hits[mtPick-1 : mtPick]
	}

	if mtFrom != "" {
		var only []mailHit
		for _, h := range hits {
			if strings.EqualFold(parseFrom(h.From).Address, mtFrom) {
				only = append(only, h)
			}
		}
		if hits = only; len(hits) == 0 {
			return fmt.Errorf("no matching mail from %s", mtFrom)
		}
	}
	withBodies(hits)
	for _, m := range hits {
		if err := handleMail(m, have); err != nil {
			return err
		}
	}
	return nil
}

// withBodies swaps previews (search, pending) for the full bodies of the inbox cache.
func withBodies(hits []mailHit) {
	var inbox []mailHit
	runToolJSON("mailctl", []string{"inbox", "--count", "500", "--json"}, &inbox)
	for i := range hits {
		for _, x := range inbox {
			if x.Subject == hits[i].Subject && x.From == hits[i].From && len(x.Body) > len(hits[i].Body) {
				hits[i].Body = x.Body
				break
			}
		}
	}
}

func handleMail(m mailHit, have map[string]bool) error {
	body := m.Body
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

	addr := parseFrom(m.From)
	// braces would be run as a template by `mailctl draft`
	name, _, _ := strings.Cut(strings.NewReplacer("{", "", "}", "").Replace(addr.Name), " ")
	who := addr.Name
	if who == "" {
		who = addr.Address
	}
	due := mtDue
	if due == "" {
		due = now.AddDate(0, 0, 2).Format("2006-01-02")
	}
	title := "Antworten: " + m.Subject + " (" + who + ")"
	fmt.Fprintf(cliOut, "\nTask: %s\nDue:  %s\n%s\n", title, due, strings.Join(notes, "\n"))
	if have[title] {
		fmt.Fprintln(cliOut, "– task exists already, skipped")
		return nil
	}
	if mtDry {
		return nil
	}

	taskArgs := []string{"add", title, "--due", due, "--notes", strings.Join(notes, "\n")}
	if mtList != "" {
		taskArgs = append(taskArgs, "--list", mtList)
	}
	if out, err := exec.Command("taskctl", taskArgs...).CombinedOutput(); err != nil {
		return fmt.Errorf("taskctl: %s", firstLine(string(out)))
	}
	have[title] = true
	fmt.Fprintln(cliOut, "✓ task created")

	if mtHold {
		for _, d := range dates {
			if len(busy[d]) > 0 {
				continue
			}
			// "--" keeps a title that starts with a dash from being read as a flag
			out, err := exec.Command("calctl", "add", "--date", d.Format("2006-01-02"), "--all-day", "--cal", mtCal,
				"--", "❓ ANFRAGE "+who+" – "+m.Subject).CombinedOutput()
			if err != nil {
				return fmt.Errorf("calctl add: %s", firstLine(string(out)))
			}
			fmt.Fprintln(cliOut, "✓ held", d.Format("02.01.2006"), "in", mtCal)
		}
	}

	if !mtDraft {
		return nil
	}
	if !strings.Contains(addr.Address, "@") || strings.ContainsAny(addr.Address, "\"\n,[] ") {
		fmt.Fprintf(cliOut, "– no usable sender address in %q, draft skipped\n", m.From)
		return nil
	}
	text := replyBody(name, dates, busy)
	if tpl := replyTemplate(m.Subject); tpl != "" {
		text = fillTemplate(tpl, name, dates, busy)
	}
	account := ""
	if mtAccount != "" {
		account = fmt.Sprintf("account: %q\n", mtAccount)
	}
	// %q yields valid YAML double-quoted scalars; subject and sender are untrusted.
	md := fmt.Sprintf("---\nto: [%q]\nsubject: %q\n%s---\n%s", addr.Address, "Re: "+m.Subject, account, text)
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

// parseFrom also reads "Last, First (x@y) <x@y>", which net/mail rejects.
func parseFrom(from string) *mail.Address {
	if a, err := mail.ParseAddress(from); err == nil {
		return a
	}
	if i := strings.LastIndex(from, "<"); i >= 0 && strings.HasSuffix(from, ">") {
		return &mail.Address{Name: strings.TrimSpace(from[:i]), Address: from[i+1 : len(from)-1]}
	}
	return &mail.Address{Address: strings.TrimSpace(from)}
}
