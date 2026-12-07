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
