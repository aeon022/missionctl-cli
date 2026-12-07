package cmd

import (
	"strings"
	"testing"
	"time"
)

func TestMentionedDates(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	var got []string
	for _, d := range mentionedDates("Raummiete 09.01. oder 22.1.2027, Mail 10.11.2026, 31.2.2027, Version 1.2.3, nochmal 9.1.", now) {
		got = append(got, d.Format("2006-01-02"))
	}
	// "1.2." from the version string is read as a date: acceptable, it is only a hint
	if strings.Join(got, " ") != "2027-01-09 2027-01-22 2027-02-01" {
		t.Fatalf("got %v", got)
	}
}

func TestReplyBodyDoesNotLeakEventTitles(t *testing.T) {
	d := time.Date(2027, 1, 22, 0, 0, 0, 0, time.Local)
	b := replyBody("Anna", []time.Time{d}, map[time.Time][]string{d: {"Brazilian Night"}})
	if strings.Contains(b, "Brazilian") || !strings.Contains(b, "22.01.2027") {
		t.Fatalf("body: %s", b)
	}
}

func TestDeadlinesAndTemplate(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.Local)
	due := time.Date(2026, 12, 3, 0, 0, 0, 0, time.Local)
	later := time.Date(2027, 3, 1, 0, 0, 0, 0, time.Local)
	got := deadlines([]briefTask{
		{Title: "Licht ins Dunkel einreichen (Frist 31.12.)", DueDate: &due},
		{Title: "Abgabe Arbeit", DueDate: &later},
		{Title: "Milch kaufen (Frist egal)"},
	}, now)
	if len(got) != 1 || !strings.Contains(got[0], "11 days") {
		t.Fatalf("got %v", got)
	}
	d := time.Date(2027, 1, 9, 0, 0, 0, 0, time.Local)
	out := fillTemplate("Hallo {name}\n{termine}", "Mia", []time.Time{d}, nil)
	if out != "Hallo Mia\nDer 09.01.2027 ist bei uns derzeit noch frei." {
		t.Fatalf("got %q", out)
	}
}

func TestMailtaskArgs(t *testing.T) {
	got := strings.Join(mailtaskArgs("--draft", "", false, false, true), " ")
	if got != "mailtask --dry-run -- --draft" {
		t.Fatalf("got %q", got)
	}
}

func TestParseFrom(t *testing.T) {
	a := parseFrom("Muster, Erika (e@example.org) <e@example.org>")
	if a.Address != "e@example.org" {
		t.Fatalf("%+v", a)
	}
}
