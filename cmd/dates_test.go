package cmd

import (
	"strings"
	"testing"
	"time"
)

func TestDaysSharingAMonth(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.Local)
	for text, want := range map[string]string{
		"Workshop am 10. oder 11. 12.":     "10.12.2026 11.12.2026",
		"am 3./4.5. oder 9.1.":             "03.05.2027 04.05.2027 09.01.2027",
		"vom 10. bis 12.12.2026":           "10.12.2026 12.12.2026",
		"9.1. oder 16.1.":                  "09.01.2027 16.01.2027",
		"9.1., 16.1. und 23.1.":            "09.01.2027 16.01.2027 23.01.2027",
		"15., 16. und 17.1.":               "15.01.2027 16.01.2027 17.01.2027",
		"Kapitel 2. und 3. Stock, 1.2.3":   "01.02.2027",
		"Version 4.5 und 6 Personen, 10.,": "",
	} {
		var got []string
		for _, d := range mentionedDates(text, now) {
			got = append(got, d.Format("02.01.2006"))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: got %v, want %q", text, got, want)
		}
	}
}
