package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// inquiries is the machine-readable part of the briefing for dashboards: deadlines
// and open inquiries with the state of the dates they ask for.
var inqCal string

const holdPrefix = "❓ ANFRAGE"

type inquiryDate struct {
	Date string `json:"date"`
	Free bool   `json:"free"`
	Also int    `json:"also"` // other open inquiries for the same day
}

type inquiry struct {
	Subject string        `json:"subject"`
	From    string        `json:"from"`
	Address string        `json:"address"`
	Date    time.Time     `json:"date"`
	Dates   []inquiryDate `json:"dates"`
}

var inquiriesCmd = &cobra.Command{
	Use:   "inquiries",
	Short: "Deadlines and open inquiries as JSON (for dashboards)",
	Args:  cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		var open struct {
			Data []briefTask `json:"data"`
		}
		if !runToolJSON("taskctl", []string{"list", "--json"}, &open) {
			return fmt.Errorf("taskctl list failed")
		}
		now := time.Now()
		res := map[string]any{"deadlines": append([]deadline{}, upcoming(open.Data, now)...), "inquiries": []inquiry{}}
		// deadlines must survive a mail failure (apps without Full Disk Access)
		if list, err := openInquiries(now); err != nil {
			res["inquiries_error"] = err.Error()
		} else {
			res["inquiries"] = list
		}
		return json.NewEncoder(cliOut).Encode(res)
	},
}

func openInquiries(now time.Time) ([]inquiry, error) {
	out, err := exec.Command("mailctl", "pending", "--days", "0", "--json").Output()
	var waiting []mailHit
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return nil, fmt.Errorf("mailctl: %s", firstLine(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("mailctl: %w", err)
	}
	if err := json.Unmarshal(out, &waiting); err != nil {
		return nil, fmt.Errorf("mailctl: %s", firstLine(string(out)))
	}
	hits := matching(waiting, inquiryWords())
	withBodies(hits)
	return inquiries(hits, now, busyOn)
}

func init() {
	inquiriesCmd.Flags().StringVar(&inqCal, "cal", "", "Calendar that decides whether a date is free")
	rootCmd.AddCommand(inquiriesCmd)
}

// inquiryWords are the names of the reply templates: what has a template is
// something people inquire about.
func inquiryWords() []string {
	files, _ := filepath.Glob(expandHome("~/.config/missionctl/templates/*.md"))
	var out []string
	for _, f := range files {
		out = append(out, strings.ToLower(strings.TrimSuffix(filepath.Base(f), ".md")))
	}
	return out
}

func matching(mails []mailHit, words []string) (out []mailHit) {
	for _, m := range mails {
		for _, w := range words {
			if strings.Contains(strings.ToLower(m.Subject), w) {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

func busyOn(day time.Time) (bool, error) {
	iso := day.Format("2006-01-02")
	out, err := exec.Command("calctl", "list", "--from", iso, "--to", iso, "--format", "json").Output()
	var ev struct {
		Data []struct {
			Title    string `json:"title"`
			Calendar string `json:"calendar"`
		} `json:"data"`
	}
	if err != nil || json.Unmarshal(out, &ev) != nil {
		return false, fmt.Errorf("calendar check for %s failed", iso)
	}
	for _, e := range ev.Data {
		inCal := e.Calendar == inqCal || (inqCal == "" && !strings.Contains(e.Calendar, "Feiertage"))
		if inCal && !strings.HasPrefix(e.Title, holdPrefix) {
			return true, nil
		}
	}
	return false, nil
}

func inquiries(hits []mailHit, now time.Time, busy func(time.Time) (bool, error)) ([]inquiry, error) {
	out := []inquiry{}
	who := map[string]map[string]bool{} // date → senders
	for _, m := range hits {
		addr := parseFrom(m.From)
		name := addr.Name
		if name == "" {
			name = addr.Address
		}
		q := inquiry{Subject: m.Subject, From: name, Address: addr.Address, Date: m.Date, Dates: []inquiryDate{}}
		body := m.Body
		if len(body) > 2000 {
			body = body[:2000]
		}
		for _, d := range mentionedDates(m.Subject+"\n"+body, now) {
			taken, err := busy(d)
			if err != nil {
				return nil, err
			}
			iso := d.Format("2006-01-02")
			if who[iso] == nil {
				who[iso] = map[string]bool{}
			}
			who[iso][addr.Address] = true
			q.Dates = append(q.Dates, inquiryDate{Date: iso, Free: !taken})
		}
		out = append(out, q)
	}
	for i := range out {
		for j := range out[i].Dates {
			out[i].Dates[j].Also = len(who[out[i].Dates[j].Date]) - 1
		}
	}
	return out, nil
}
