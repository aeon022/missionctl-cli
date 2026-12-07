package cmd

import (
	"testing"
	"time"
)

func TestInquiriesFlagSharedAndBusyDates(t *testing.T) {
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.Local)
	mail := func(from, body string) mailHit {
		return mailHit{briefMail: briefMail{Subject: "Raummiete", From: from}, Body: body}
	}
	hits := matching([]mailHit{
		mail("A <a@example.org>", "am 9.1. bitte"),
		mail("B <b@example.org>", "9.1. oder 16.1."),
		{briefMail: briefMail{Subject: "Newsletter"}},
	}, []string{"raummiete"})
	got, err := inquiries(hits, now, func(d time.Time) (bool, error) { return d.Day() == 16, nil })
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v %v", got, err)
	}
	if d := got[0].Dates[0]; !d.Free || d.Also != 1 || d.Date != "2027-01-09" {
		t.Errorf("shared date: %+v", d)
	}
	if d := got[1].Dates[1]; d.Free || d.Also != 0 {
		t.Errorf("busy date: %+v", d)
	}
}
