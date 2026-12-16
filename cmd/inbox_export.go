package cmd

// The phone side of missionctl inbox: listen.json (pick lists for the shortcuts) and
// uebersicht.html (a self-contained day page the "mc Übersicht" shortcut opens).
// Never reads healthctl: health data stays on the Mac.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var exportBriefing = func(now time.Time) string {
	var b bytes.Buffer
	printBriefing(&b, gatherBriefing(), now)
	return b.String()
}

var defaultKategorien = []string{"Lebensmittel", "Essen & Trinken", "Transport", "Haushalt", "Freizeit", "Kleidung", "Sonstiges"}

type exportHabit struct {
	Name     string `json:"name"`
	Erledigt bool   `json:"erledigt"`
}

type exportListen struct {
	Stand        string        `json:"stand"`
	Kategorien   []string      `json:"kategorien"`
	Gewohnheiten []exportHabit `json:"gewohnheiten"`
	Timer        struct {
		Laeuft  bool   `json:"laeuft"`
		Aufgabe string `json:"aufgabe"`
		Seit    string `json:"seit,omitempty"`
	} `json:"timer"`
	Projekte []string `json:"projekte"`
	// plain string list, because "Choose from List" in Shortcuts shows dictionaries badly
	OffeneGewohnheiten []string `json:"offene_gewohnheiten"`
	Aufgaben           []string `json:"aufgaben"`
	Fehler             int      `json:"fehler"`
}

func inboxJSON(v any, tool string, args ...string) bool {
	out, err := inboxRun(tool, args...)
	return err == nil && json.Unmarshal(out, v) == nil
}

func uniqSorted(in []string) []string {
	seen, out := map[string]bool{}, []string{}
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func gatherListen(dir string, now time.Time) exportListen {
	l := exportListen{Stand: now.Format(time.RFC3339), Gewohnheiten: []exportHabit{}}

	var tx []struct{ Category string }
	cats := append([]string{}, defaultKategorien...)
	if inboxJSON(&tx, "budgetctl", "list", "--json", "-n", "200") {
		for _, t := range tx {
			cats = append(cats, t.Category)
		}
	}
	l.Kategorien = uniqSorted(cats)

	var hb struct {
		Data []struct {
			Name         string `json:"name"`
			CheckedToday bool   `json:"checked_today"`
		} `json:"data"`
	}
	if inboxJSON(&hb, "habctl", "today", "--json") {
		for _, h := range hb.Data {
			l.Gewohnheiten = append(l.Gewohnheiten, exportHabit{h.Name, h.CheckedToday})
			if !h.CheckedToday {
				l.OffeneGewohnheiten = append(l.OffeneGewohnheiten, h.Name)
			}
		}
	}

	var st struct {
		Running   bool      `json:"running"`
		Task      string    `json:"task"`
		StartedAt time.Time `json:"started_at"`
	}
	if inboxJSON(&st, "timectl", "status", "--json") && st.Running {
		l.Timer.Laeuft, l.Timer.Aufgabe, l.Timer.Seit = true, st.Task, st.StartedAt.Local().Format("15:04")
	}

	var lg struct {
		Entries []struct{ Task, Project string } `json:"entries"`
	}
	var projs, tasks []string
	if inboxJSON(&lg, "timectl", "log", "--days", "30", "--json") {
		for _, e := range lg.Entries {
			if !strings.HasPrefix(e.Task, "-") { // test entries
				projs, tasks = append(projs, e.Project), append(tasks, e.Task)
			}
		}
	}
	l.Projekte, l.Aufgaben = append([]string{ohneProjekt}, uniqSorted(projs)...), uniqSorted(tasks)
	if l.OffeneGewohnheiten == nil {
		l.OffeneGewohnheiten = []string{}
	}

	failed, _ := filepath.Glob(filepath.Join(dir, "inbox", "failed", "*.json"))
	l.Fehler = len(failed)
	return l
}

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func renderUebersicht(l exportListen, budget string, briefing string, now time.Time) string {
	e := html.EscapeString
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="de"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>missionctl</title><style>
:root{color-scheme:dark}body{margin:0;padding:20px 16px 40px;background:#0a0a0f;color:#e6e6ea;font:16px/1.45 -apple-system,system-ui,sans-serif}
h1{font:600 20px ui-monospace,SFMono-Regular,monospace;margin:0 0 2px}h1 span{color:#00d97e}.stand{color:#8a8a99;font-size:13px;margin-bottom:18px}
section{background:#13131a;border:1px solid #23232e;border-radius:12px;padding:14px 16px;margin-bottom:12px}h2{font-size:13px;text-transform:uppercase;letter-spacing:.06em;color:#8a8a99;margin:0 0 8px}
ul{list-style:none;margin:0;padding:0}li{padding:3px 0}.ok{color:#00d97e}.offen{color:#e6e6ea}.warn{background:#2a1515;border-color:#5c2424;color:#ffb4b4}
pre{white-space:pre-wrap;overflow-wrap:anywhere;font:13px/1.5 ui-monospace,SFMono-Regular,monospace;margin:0;color:#c9c9d4}
</style></head><body>`)
	fmt.Fprintf(&b, `<h1>mission<span>ctl</span></h1><div class="stand">Stand: %s</div>`, e(now.Format("02.01.2006 15:04")))
	if l.Fehler > 0 {
		fmt.Fprintf(&b, `<section class="warn">%d Eintrag/Einträge vom iPhone konnten nicht verbucht werden: siehe iCloud Drive → Shortcuts → missionctl → inbox → failed.</section>`, l.Fehler)
	}
	b.WriteString(`<section><h2>Timer</h2>`)
	if l.Timer.Laeuft {
		fmt.Fprintf(&b, `<div class="ok">▶ %s, seit %s</div>`, e(l.Timer.Aufgabe), e(l.Timer.Seit))
	} else {
		b.WriteString(`<div>kein Timer läuft</div>`)
	}
	b.WriteString(`</section><section><h2>Gewohnheiten heute</h2><ul>`)
	for _, h := range l.Gewohnheiten {
		if h.Erledigt {
			fmt.Fprintf(&b, `<li class="ok">✓ %s</li>`, e(h.Name))
		} else {
			fmt.Fprintf(&b, `<li class="offen">○ %s</li>`, e(h.Name))
		}
	}
	if len(l.Gewohnheiten) == 0 {
		b.WriteString(`<li>keine</li>`)
	}
	b.WriteString(`</ul></section>`)
	if budget != "" {
		fmt.Fprintf(&b, `<section><h2>Budget diesen Monat</h2><div>%s</div></section>`, e(budget))
	}
	if strings.TrimSpace(briefing) != "" {
		fmt.Fprintf(&b, `<section><h2>Briefing</h2><pre>%s</pre></section>`, e(ansiRE.ReplaceAllString(briefing, "")))
	}
	b.WriteString(`</body></html>`)
	return b.String()
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func writeExport(dir string, now time.Time) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	l := gatherListen(dir, now)
	js, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(dir, "listen.json"), js); err != nil {
		return err
	}
	var sum struct{ Income, Expenses, Net float64 }
	budget := ""
	if inboxJSON(&sum, "budgetctl", "summary", "--json") {
		budget = fmt.Sprintf("Ausgaben %.2f € · Einnahmen %.2f € · Saldo %.2f €", abs(sum.Expenses), sum.Income, sum.Net)
		budget = strings.ReplaceAll(budget, ".", ",")
	}
	return writeAtomic(filepath.Join(dir, "uebersicht.html"), []byte(renderUebersicht(l, budget, exportBriefing(now), now)))
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}
