package cmd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeInbox points the inbox at a temp dir and records every tool call instead of running it.
func fakeInbox(t *testing.T, fail map[string]bool) (dir string, calls *[]string) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("MISSIONCTL_INBOX_DIR", dir)
	if err := os.MkdirAll(filepath.Join(dir, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	var got []string
	old := inboxRun
	t.Cleanup(func() { inboxRun = old })
	inboxRun = func(name string, args ...string) ([]byte, error) {
		got = append(got, name+" "+strings.Join(args, " "))
		if fail[name] {
			return []byte("boom"), errors.New("exit status 1")
		}
		return nil, nil
	}
	return dir, &got
}

func put(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "inbox", name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func inExists(dir string, parts ...string) bool {
	_, err := os.Stat(filepath.Join(append([]string{dir}, parts...)...))
	return err == nil
}

func TestInboxCommand(t *testing.T) {
	dir := "/x"
	cases := []struct {
		json, name string
		args       []string
	}{
		{`{"v":1,"art":"ausgabe","zeit":"2026-12-16T09:12:00+01:00","daten":{"betrag":4.8,"kategorie":"Essen","notiz":"Kaffee"}}`,
			"budgetctl", []string{"add", "Kaffee", "-c", "Essen", "-d", "2026-12-16", "--", "-4.80"}},
		{`{"v":1,"art":"ausgabe","zeit":"2026-12-16T09:12:00+01:00","daten":{"betrag":"4,80","kategorie":"Essen"}}`,
			"budgetctl", []string{"add", "Essen", "-c", "Essen", "-d", "2026-12-16", "--", "-4.80"}},
		{`{"v":1,"art":"beleg","zeit":"2026-12-16T09:12:00+01:00","daten":{"datei":"a.jpg"}}`,
			"receiptctl", []string{"add", "/x/inbox/a.jpg"}},
		{`{"v":1,"art":"gewohnheit","zeit":"2026-12-15T23:30:00+01:00","daten":{"name":"Laufen"}}`,
			"habctl", []string{"check", "Laufen", "--date", "2026-12-15"}},
		{`{"v":1,"art":"timer","zeit":"2026-12-16T09:12:00+01:00","daten":{"aktion":"start","aufgabe":"Website","projekt":"a83"}}`,
			"timectl", []string{"start", "Website", "-p", "a83", "--at", "2026-12-16T09:12:00+01:00"}},
		{`{"v":1,"art":"timer","zeit":"2026-12-16T10:00:00+01:00","daten":{"aktion":"stop"}}`,
			"timectl", []string{"stop", "--at", "2026-12-16T10:00:00+01:00"}},
	}
	for _, c := range cases {
		e, err := parseInboxEntry([]byte(c.json))
		if err != nil {
			t.Fatal(err)
		}
		name, args, err := inboxCommand(e, dir)
		if err != nil || name != c.name || !reflect.DeepEqual(args, c.args) {
			t.Errorf("%s:\n got %s %q (%v)\nwant %s %q", c.json, name, args, err, c.name, c.args)
		}
	}
	for _, bad := range []string{
		`{"v":1,"art":"medikament","zeit":"2026-12-16T09:12:00+01:00","daten":{"name":"x"}}`,
		`{"v":1,"art":"ausgabe","zeit":"2026-12-16T09:12:00+01:00","daten":{"betrag":"abc"}}`,
		`{"v":1,"art":"gewohnheit","zeit":"2026-12-16T09:12:00+01:00","daten":{}}`,
		`{"v":1,"art":"timer","zeit":"2026-12-16T09:12:00+01:00","daten":{"aktion":"pause"}}`,
		`{"v":1,"art":"beleg","zeit":"2026-12-16T09:12:00+01:00","daten":{"datei":"../../etc/passwd"}}`,
	} {
		e, err := parseInboxEntry([]byte(bad))
		if err == nil {
			_, _, err = inboxCommand(e, dir)
		}
		if err == nil {
			t.Errorf("want error for %s", bad)
		}
	}
}

func TestProcessInbox(t *testing.T) {
	dir, calls := fakeInbox(t, map[string]bool{"habctl": true})
	put(t, dir, "2026-12-16T09-12-00-ausgabe-a.json", `{"v":1,"art":"ausgabe","zeit":"2026-12-16T09:12:00+01:00","daten":{"betrag":4.8,"kategorie":"Essen"}}`)
	put(t, dir, "2026-12-16T08-00-00-timer-b.json", `{"v":1,"art":"timer","zeit":"2026-12-16T08:00:00+01:00","daten":{"aktion":"start","aufgabe":"W"}}`)
	put(t, dir, "2026-12-16T09-30-00-gewohnheit-c.json", `{"v":1,"art":"gewohnheit","zeit":"2026-12-16T09:30:00+01:00","daten":{"name":"Laufen"}}`)
	put(t, dir, "2026-12-16T09-40-00-kaputt-d.json", `{nope`)
	put(t, dir, ".2026-12-16T09-50-00-ausgabe-e.json.icloud", `placeholder`)
	put(t, dir, "2026-12-16T10-00-00-beleg-f.json", `{"v":1,"art":"beleg","zeit":"2026-12-16T10:00:00+01:00","daten":{"datei":"2026-12-16T10-00-00-beleg-f.jpg"}}`)
	put(t, dir, "2026-12-16T10-05-00-beleg-g.json", `{"v":1,"art":"beleg","zeit":"2026-12-16T10:05:00+01:00","daten":{"datei":"2026-12-16T10-05-00-beleg-g.jpg"}}`)
	put(t, dir, "2026-12-16T10-05-00-beleg-g.jpg", `jpeg`)

	ok, failed, skipped, err := processInbox(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ok != 3 || failed != 2 || skipped != 2 {
		t.Fatalf("ok=%d failed=%d skipped=%d, want 3/2/2 (calls %q)", ok, failed, skipped, *calls)
	}
	// sorted by file name: the 08:00 timer start runs first
	if !strings.HasPrefix((*calls)[0], "timectl start") {
		t.Errorf("first call %q, want the timer start", (*calls)[0])
	}
	if !inExists(dir, "inbox", "done", "2026-12-16T10-05-00-beleg-g.jpg") || !inExists(dir, "inbox", "done", "2026-12-16T10-05-00-beleg-g.json") {
		t.Error("receipt json and photo must both move to done/")
	}
	for _, n := range []string{"2026-12-16T09-30-00-gewohnheit-c", "2026-12-16T09-40-00-kaputt-d"} {
		if !inExists(dir, "inbox", "failed", n+".json") || !inExists(dir, "inbox", "failed", n+".error.txt") {
			t.Errorf("%s must be in failed/ with an .error.txt", n)
		}
	}
	if !inExists(dir, "inbox", "2026-12-16T10-00-00-beleg-f.json") || !inExists(dir, "inbox", ".2026-12-16T09-50-00-ausgabe-e.json.icloud") {
		t.Error("receipt without photo and iCloud placeholder must stay for the next run")
	}

	// a second run books nothing twice
	*calls = nil
	if ok, _, _, _ := processInbox(dir); ok != 0 || len(*calls) != 0 {
		t.Fatalf("second run booked again: %q", *calls)
	}
}

func TestProcessInboxLeftoverInProgress(t *testing.T) {
	dir, calls := fakeInbox(t, nil)
	// a run that died between booking and moving leaves the file in .work/: never book it again
	if err := os.MkdirAll(filepath.Join(dir, "inbox", ".work"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inbox", ".work", "x.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, failed, _, _ := processInbox(dir); failed != 1 || len(*calls) != 0 || !inExists(dir, "inbox", "failed", "x.error.txt") {
		t.Fatalf("leftover must go to failed/ unbooked: failed=%d calls=%q", failed, *calls)
	}
}

func TestProcessInboxLocked(t *testing.T) {
	dir, calls := fakeInbox(t, nil)
	put(t, dir, "a.json", `{"v":1,"art":"gewohnheit","zeit":"2026-12-16T09:30:00+01:00","daten":{"name":"Laufen"}}`)
	held, _ := withFileLock(filepath.Join(dir, "inbox", ".inbox.lock"), false, func() {
		if ok, _, _, err := processInbox(dir); ok != 0 || err != nil || len(*calls) != 0 {
			t.Errorf("locked run must do nothing: ok=%d err=%v", ok, err)
		}
	})
	if !held {
		t.Fatal("could not take the lock")
	}
}

func TestWriteExport(t *testing.T) {
	dir := t.TempDir()
	old, oldB := inboxRun, exportBriefing
	t.Cleanup(func() { inboxRun, exportBriefing = old, oldB })
	exportBriefing = func(time.Time) string { return "\x1b[1mTermine\x1b[0m <b>2</b>" }
	inboxRun = func(name string, args ...string) ([]byte, error) {
		switch name + " " + args[0] {
		case "habctl today":
			return []byte(`{"data":[{"name":"<script>x</script>","checked_today":false},{"name":"Laufen","checked_today":true}]}`), nil
		case "budgetctl list":
			return []byte(`[{"Category":"Kaffee"},{"Category":""}]`), nil
		case "timectl status":
			return []byte(`{"running":true,"task":"Website","started_at":"2026-12-16T09:12:00+01:00"}`), nil
		case "healthctl today":
			t.Fatal("export must never call healthctl")
		}
		return nil, errors.New("not installed")
	}
	if err := os.MkdirAll(filepath.Join(dir, "inbox", "failed"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "inbox", "failed", "a.json"), []byte("{}"), 0o600)

	if err := writeExport(dir, time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local)); err != nil {
		t.Fatal(err)
	}
	var l exportListen
	b, _ := os.ReadFile(filepath.Join(dir, "listen.json"))
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	if !l.Timer.Laeuft || l.Timer.Aufgabe != "Website" || l.Fehler != 1 || len(l.Gewohnheiten) != 2 {
		t.Errorf("listen.json: %+v", l)
	}
	if !contains(l.Kategorien, "Kaffee") || !contains(l.Kategorien, "Sonstiges") || contains(l.Kategorien, "") {
		t.Errorf("kategorien: %q", l.Kategorien)
	}
	h, _ := os.ReadFile(filepath.Join(dir, "uebersicht.html"))
	s := string(h)
	for _, bad := range []string{"<script>", "\x1b[", "<b>2"} {
		if strings.Contains(s, bad) {
			t.Errorf("uebersicht.html contains %q", bad)
		}
	}
	for _, want := range []string{"&lt;script&gt;", "✓ Laufen", "▶ Website", "konnten nicht verbucht", "Termine"} {
		if !strings.Contains(s, want) {
			t.Errorf("uebersicht.html misses %q", want)
		}
	}
	if strings.Contains(strings.ToLower(s), "health") || strings.Contains(strings.ToLower(string(b)), "health") {
		t.Error("export mentions health data")
	}
}

func contains(xs []string, x string) bool {
	for _, s := range xs {
		if s == x {
			return true
		}
	}
	return false
}

func TestInboxPlist(t *testing.T) {
	p := inboxPlist("/u/.local/bin/missionctl", "/icloud/missionctl", "/logs")
	for _, want := range []string{"<string>/icloud/missionctl/inbox</string>", "<integer>600</integer>", "sh.missionctl.inbox", "<string>inbox</string>"} {
		if !strings.Contains(p, want) {
			t.Errorf("plist misses %q", want)
		}
	}
}

func TestInboxDoctorLine(t *testing.T) {
	dir := t.TempDir()
	if inboxDoctorLine(dir, "ok", "x") != "" {
		t.Error("no inbox set up: doctor must stay silent")
	}
	os.MkdirAll(filepath.Join(dir, "inbox", "failed"), 0o700)
	os.WriteFile(filepath.Join(dir, "inbox", "failed", "a.json"), nil, 0o600)
	if l := inboxDoctorLine(dir, "ok", "x"); !strings.Contains(l, "1 Eintrag") {
		t.Errorf("got %q", l)
	}
}

func TestParseInboxEntryFlatShortcutForm(t *testing.T) {
	e, err := parseInboxEntry([]byte(`{"art":"timer","zeit":"2026-12-16T09:12+01:00","aktion":"start","aufgabe":"W","projekt":"ohne Projekt"}`))
	if err != nil {
		t.Fatal(err)
	}
	name, args, err := inboxCommand(e, "/x")
	want := []string{"start", "W", "--at", "2026-12-16T09:12:00+01:00"}
	if err != nil || name != "timectl" || !reflect.DeepEqual(args, want) {
		t.Fatalf("got %s %q %v, want timectl %q", name, args, err, want)
	}
	if _, err := parseInboxEntry([]byte(`{"art":"timer","zeit":"gestern"}`)); err == nil {
		t.Error("bad zeit must fail")
	}
}
