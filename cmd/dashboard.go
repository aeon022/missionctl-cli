package cmd

import (
	"context"
	"fmt"
	"github.com/aeon022/missionctl-core/themepicker"
	"image/color"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/aeon022/missionctl-core/activity"
	"github.com/aeon022/missionctl-core/keymap"
	"github.com/aeon022/missionctl-core/overlay"
	"github.com/aeon022/missionctl-core/theme"
	"github.com/aeon022/missionctl-core/ui"
	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"
)

type dashboardCard struct {
	key    string
	icon   string
	label  string
	tool   string // binary to launch on keypress; "" = no jump target
	color  color.Color
	value  func(now time.Time) cardStatus
	action func() (string, error) // "x" quick action; nil = none for this card
}

// allDashboardCards is every card the dashboard knows; dashboardCards is the
// subset/order the user chose in dashboard.yaml (default: all).
// Card title colors are ANSI palette entries (0-15), so they follow the
// terminal theme like the default `terminal` preset does.
var allDashboardCards = []dashboardCard{
	{"1", "✓", "Tasks", "taskctl", lipgloss.Color("12"), func(_ time.Time) cardStatus { return taskStatus() }, quickCompleteTask},
	{"2", "📅", "Calendar", "calctl", lipgloss.Color("10"), calStatus, nil},
	{"3", "⏱", "Timer", "timectl", lipgloss.Color("11"), timerStatus, quickStopTimer},
	{"4", "📔", "Diary", "diaryctl", lipgloss.Color("13"), func(_ time.Time) cardStatus { return diaryStatus() }, nil},
	{"5", "💰", "Budget", "budgetctl", lipgloss.Color("3"), budgetStatus, nil},
	{"6", "🔥", "Habits", "habctl", lipgloss.Color("14"), habitStatus, quickCheckHabit},
	{"7", "📝", "Notes", "notectl", lipgloss.Color("5"), noteStatus, nil},
	{"8", "✉", "Mail", "mailctl", lipgloss.Color("4"), func(_ time.Time) cardStatus { return mailStatus() }, nil},
	{"9", "💊", "Health", "healthctl", lipgloss.Color("9"), healthStatus, nil},
	{"0", "📈", "Invest", "investctl", lipgloss.Color("2"), investStatus, nil},
	{"i", "📄", "Invoices", "invoicectl", lipgloss.Color("6"), invoiceStatus, nil},
	{"w", "🏦", "Wealth", "budgetctl", lipgloss.Color("10"), wealthCard, nil},
	{"e", "🧾", "Receipts", "receiptctl", lipgloss.Color("5"), receiptStatus, nil},
	{"c", "👥", "People", "rolodexctl", lipgloss.Color("13"), peopleStatus, nil},
	{"p", "📣", "Postctl", "postctl", lipgloss.Color("13"), postctlStatus, nil},
}

var dashboardCards = hideUninstalled(filterCards(allDashboardCards, loadCardIDs()), "healthctl", "investctl", "invoicectl", "receiptctl", "rolodexctl", "postctl")

// hideUninstalled drops the named tools' cards when their binary is missing —
// these two are private-data tools most setups won't have.
func hideUninstalled(cards []dashboardCard, tools ...string) []dashboardCard {
	var out []dashboardCard
	for i, c := range cards {
		if slices.Contains(tools, c.tool) {
			if _, err := exec.LookPath(c.tool); err != nil {
				continue
			}
		}
		if i < 9 {
			c.key = strconv.Itoa(len(out) + 1)
		}
		out = append(out, c)
	}
	return out
}

// healthStatus shows counts only — never medication names on a shared screen.
func healthStatus(_ time.Time) cardStatus {
	var r struct {
		Done, Total, Due int
		Next             string
	}
	if !runToolJSON("healthctl", []string{"today", "--json"}, &r) {
		return cardStatus{text: "–  not configured"}
	}
	if r.Total == 0 {
		return cardStatus{text: "no doses today"}
	}
	text := fmt.Sprintf("%d/%d doses taken", r.Done, r.Total)
	switch {
	case r.Due > 0:
		return cardStatus{text: text + fmt.Sprintf("\n%d due now", r.Due), urgency: urgencyWarn}
	case r.Next != "":
		return cardStatus{text: text + "\nnext " + r.Next}
	}
	return cardStatus{text: text + "\nall done"}
}

// invoiceStatus shows counts and the open sum only — never customers or single amounts on a shared screen.
func invoiceStatus(_ time.Time) cardStatus {
	var rows []struct {
		State     string `json:"state"`
		OpenCents int64  `json:"open_cents"`
		Currency  string `json:"currency"`
	}
	if !runToolJSON("invoicectl", []string{"list", "--json"}, &rows) {
		return cardStatus{text: "–  not configured"}
	}
	var open, overdue, drafts int
	var sum int64
	for _, r := range rows {
		switch r.State {
		case "draft":
			drafts++
		case "overdue":
			overdue++
		}
		if r.OpenCents > 0 {
			open++
			if r.Currency == "EUR" {
				sum += r.OpenCents
			}
		}
	}
	if open == 0 && drafts == 0 {
		return cardStatus{text: "nothing open"}
	}
	text := fmt.Sprintf("%d open · %.0f EUR", open, float64(sum)/100)
	if drafts > 0 {
		text += fmt.Sprintf("\n%d draft(s)", drafts)
	}
	if overdue > 0 {
		return cardStatus{text: text + fmt.Sprintf("\n%d overdue", overdue), urgency: urgencyWarn}
	}
	return cardStatus{text: text}
}

// wealthCard is the Wealth row of `missionctl status` as a card; jumping in opens budgetctl.
func wealthCard(_ time.Time) cardStatus {
	if w := wealthStatus(); w.text != "" {
		return w
	}
	return cardStatus{text: "no balances yet\nbudgetctl balance set"}
}

// peopleStatus shows counts only — never names on a shared screen.
func peopleStatus(_ time.Time) cardStatus {
	var r struct {
		Count int `json:"count"`
	}
	if !runToolJSON("rolodexctl", []string{"due", "--json"}, &r) {
		return cardStatus{text: "–  not configured"}
	}
	var all []struct {
		Cadence int `json:"cadence_days"`
	}
	withRhythm := 0
	if runToolJSON("rolodexctl", []string{"list", "--json", "--rhythm"}, &all) {
		withRhythm = len(all)
	}
	switch {
	case withRhythm == 0:
		return cardStatus{text: "no rhythms set\nrolodexctl rhythm NAME DAYS"}
	case r.Count == 0:
		return cardStatus{text: fmt.Sprintf("all caught up\n%d people with a rhythm", withRhythm)}
	}
	return cardStatus{text: fmt.Sprintf("%d overdue\n%d people with a rhythm", r.Count, withRhythm), urgency: urgencyWarn}
}

// receiptStatus shows counts only — never suppliers or amounts on a shared screen.
func receiptStatus(_ time.Time) cardStatus {
	var r struct {
		Data []struct {
			Status   string `json:"status"`
			Reviewed bool   `json:"reviewed"`
			TxnRef   string `json:"txn_ref"`
		} `json:"data"`
	}
	if !runToolJSON("receiptctl", []string{"list", "--json"}, &r) {
		return cardStatus{text: "–  not configured"}
	}
	if len(r.Data) == 0 {
		return cardStatus{text: "no receipts yet"}
	}
	var unclear, unchecked, unmatched int
	for _, x := range r.Data {
		if x.Status != "ok" && !x.Reviewed {
			unclear++
		}
		if !x.Reviewed {
			unchecked++
		}
		if x.TxnRef == "" {
			unmatched++
		}
	}
	text := fmt.Sprintf("%d receipts\n%d unchecked · %d without booking", len(r.Data), unchecked, unmatched)
	if unclear > 0 {
		return cardStatus{text: text + fmt.Sprintf("\n%d need a look", unclear), urgency: urgencyWarn}
	}
	return cardStatus{text: text}
}

func investStatus(_ time.Time) cardStatus {
	var r struct {
		Data struct {
			Totals []struct {
				Currency         string
				Value, DayChange float64
			}
		} `json:"data"`
	}
	if !runToolJSON("investctl", []string{"summary", "--json"}, &r) {
		return cardStatus{text: "–  not configured"}
	}
	if len(r.Data.Totals) == 0 {
		return cardStatus{text: "no holdings yet"}
	}
	t := r.Data.Totals[0]
	return cardStatus{text: fmt.Sprintf("%.0f %s\nday %+.2f", t.Value, t.Currency, t.DayChange)}
}

// quickCompleteTask/quickCheckHabit/quickStopTimer re-fetch the same --json
// data their card's status function already showed, act on the first
// actionable item, and shell out to the tool's own write command — no new
// data path, just acting on what's already on screen instead of requiring
// a trip into the full tool for a one-line action.

func quickCompleteTask() (string, error) {
	var resp struct {
		Data []struct {
			Title string `json:"title"`
			List  string `json:"list"`
		} `json:"data"`
	}
	if !runToolJSON("taskctl", []string{"today", "--json"}, &resp) || len(resp.Data) == 0 {
		return "", fmt.Errorf("no due task to complete")
	}
	t := resp.Data[0]
	args := []string{"done", t.Title}
	if t.List != "" {
		args = append(args, "--list", t.List)
	}
	if out, err := exec.Command("taskctl", args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return "completed: " + t.Title, nil
}

func quickCheckHabit() (string, error) {
	var resp struct {
		Data []struct {
			Name         string `json:"name"`
			CheckedToday bool   `json:"checked_today"`
		} `json:"data"`
	}
	if !runToolJSON("habctl", []string{"today", "--json"}, &resp) {
		return "", fmt.Errorf("habctl not available")
	}
	for _, h := range resp.Data {
		if h.CheckedToday {
			continue
		}
		if out, err := exec.Command("habctl", "check", h.Name).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		return "checked: " + h.Name, nil
	}
	return "", fmt.Errorf("all habits already done today")
}

func quickStopTimer() (string, error) {
	var resp struct {
		Entries []struct {
			Running bool `json:"running"`
		} `json:"entries"`
	}
	if !runToolJSON("timectl", []string{"today", "--json"}, &resp) {
		return "", fmt.Errorf("timectl not available")
	}
	running := false
	for _, e := range resp.Entries {
		if e.Running {
			running = true
		}
	}
	if !running {
		return "", fmt.Errorf("no timer running")
	}
	if out, err := exec.Command("timectl", "stop").CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return "timer stopped", nil
}

// syncableTools are the ones that pull from an external source (Apple
// Reminders/Calendar/Mail, an Obsidian vault) and so actually have a
// `sync` subcommand. The other 4 (timectl, budgetctl, habctl, diaryctl)
// are locally-authored — their database already is the source of truth,
// there's nothing external to pull from — so they're not in this list.
var syncableTools = []string{"taskctl", "calctl", "notectl", "mailctl"}

// syncStepMsg reports one syncableTools entry finishing. Sync-all used to
// run every tool in one blocking call and just show "running…" the whole
// time — mailctl alone routinely takes 45-90s (many individual AppleScript
// round-trips per message, and slower still with no stdio attached, which
// is exactly how exec.Command runs it here), so a user checking back after
// 20-30s reasonably concluded it had silently failed. Now each tool's sync
// runs as its own step so the status line can name which one is in flight.
type syncStepMsg struct {
	idx int // index into syncableTools that just finished
	err error
}

func syncStepCmd(idx int) tea.Cmd {
	return func() tea.Msg {
		out, err := exec.Command(syncableTools[idx], "sync").CombinedOutput()
		if err != nil {
			// name the cause, not just the tool: the last output line usually says why
			if lines := strings.Split(strings.TrimSpace(string(out)), "\n"); lines[len(lines)-1] != "" {
				err = fmt.Errorf("%s", lines[len(lines)-1])
			}
		}
		return syncStepMsg{idx: idx, err: err}
	}
}

func syncStepLabel(idx int) string {
	return fmt.Sprintf("syncing %s… (%d/%d)", syncableTools[idx], idx+1, len(syncableTools))
}

// Icons are plain Unicode emoji (not Nerd Font glyphs) so they render
// correctly in any modern terminal font, not just ones with icon patches.

type tickMsg time.Time

// urgencyLevel lets a card override its normally-fixed border color to
// flag something that actually needs attention (overdue tasks, a budget
// goal blown) instead of every card always looking equally calm.
type urgencyLevel int

const (
	urgencyNormal urgencyLevel = iota
	urgencyWarn
	urgencyCritical
)

// cardStatus is what a card's value function returns: the same
// "summary\ndetail" text as before, plus how urgent it is. Bundled
// together (rather than a second parallel function) so computing urgency
// never requires re-fetching the same --json data status text already
// fetched once per refresh.
type cardStatus struct {
	text    string
	urgency urgencyLevel
	spark   []float64 // optional 7-day history, drawn as a sparkline on the card's detail line
	items   []string  // optional lines for the "d" drill-down popup, from the same fetch
	left    []string  // wide card only: left column lines
	right   []string  // wide card only: right column lines
}

type dashboardModel struct {
	gen         int        // bumped by every message except wheel scrolling: the body cache is valid only within one gen
	body        *bodyCache // shared across model copies; see gridBody
	scroll      int        // first visible body line when the dashboard is taller than the terminal
	forceH      int        // >0: render cards at exactly this height (row alignment)
	cursor      int
	err         error
	width       int
	height      int
	values      []cardStatus
	lastRefresh time.Time
	loading     bool   // a refresh is in flight; the UI stays responsive meanwhile
	loaded      []bool // per card: has a value arrived yet (else it shows "loading…")
	hover       int    // card under the mouse, -1 for none
	lastClick   int    // card of the previous left click, for double-click → launch
	lastClickAt time.Time
	showHelp    bool // "?" toggles the key reference popup
	showDrill   bool // "d" opens a read-only list of the selected card's items

	showSearch   bool // "/" opens the cross-tool search (see search.go)
	searchInput  textinput.Model
	searchTyping bool // true while the query field has focus, false while browsing results
	searchBusy   bool
	searchRan    bool
	searchHits   []SearchHit
	searchCursor int
	now          time.Time
	themePicker  themepicker.Picker // the "T" popup
	health       []string           // quiet problems (stale syncs, expiring tokens), refreshed with the cards
	actionMsg    string             // result of the last "x" quick action, cleared on next action/refresh
	actionBusy   bool
	syncFailed   []string // syncableTools entries whose step errored, accumulated across a sync-all run

	showAgenda   bool // "a" toggles between the card grid and the agenda view
	agendaLoad   bool
	agendaReady  bool             // the Today panel has agenda data (loaded with the cards)
	activity     []activity.Event // today's activity log, loaded with the cards
	agendaAllDay []agendaItem
	agendaTimed  []agendaItem

	showSettings    bool // "L" toggles the license settings screen (see settings.go)
	settingsInput   textinput.Model
	settingsBusy    bool
	settingsResults []toolResult
	settingsMsg     string
}

func newDashboardModel() dashboardModel {
	ti := textinput.New()
	ti.Placeholder = "paste your Bundle key…"
	ti.CharLimit = 200
	ti.SetWidth(50)
	ti.EchoMode = textinput.EchoPassword // a licence key is a secret: never show it on screen

	si := textinput.New()
	si.Placeholder = "search tasks, events, notes, mail, budget, diary, time, habits…"
	si.CharLimit = 120
	si.SetWidth(60)

	return dashboardModel{values: make([]cardStatus, len(dashboardCards)), loaded: make([]bool, len(dashboardCards)), now: time.Now(), width: 80, settingsInput: ti, searchInput: si, hover: -1, lastClick: -1, loading: true, body: &bodyCache{}}
}

// cardsLoadedMsg carries every card's status, fetched in parallel off the UI
// goroutine: each value() shells out to a tool's --json, and doing eight of
// those one after another inside Update froze the dashboard at startup and
// every 30 seconds.
type cardsLoadedMsg struct {
	values   []cardStatus
	at       time.Time
	activity []activity.Event
}

func refreshCmd() tea.Cmd {
	return func() tea.Msg {
		now := time.Now()
		vals := make([]cardStatus, len(dashboardCards))
		var wg sync.WaitGroup
		for i, c := range dashboardCards {
			wg.Add(1)
			go func() {
				defer wg.Done()
				vals[i] = c.value(now)
			}()
		}
		wg.Wait()
		from, to := activity.Day(now)
		evs, _ := activity.Read(from, to)
		return cardsLoadedMsg{values: vals, at: now, activity: evs}
	}
}

// startRefresh kicks off a background refresh unless one is already running.
func (m *dashboardModel) startRefresh() tea.Cmd {
	if m.loading {
		return nil
	}
	m.loading = true
	return tea.Batch(refreshCmd(), loadAgendaCmd())
}

func tickEvery(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m dashboardModel) Init() tea.Cmd {
	return tea.Batch(theme.WatchCmd(), tickEvery(time.Second), refreshCmd(), loadAgendaCmd())
}

// Update invalidates the cached body for every message but wheel scrolling, which only moves m.scroll.
// A trackpad sends dozens of wheel events a second and rebuilding the whole grid for each made scrolling stutter.
func (m dashboardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if c, ok := theme.Watch(msg); ok {
		return m, c
	}
	if _, wheel := msg.(tea.MouseWheelMsg); !wheel {
		m.gen++
	}
	return m.update(msg)
}

func (m dashboardModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if next, cmd, handled := m.settingsMsgUpdate(msg); handled {
		return next, cmd
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case tea.MouseMotionMsg:
		m.hover = -1
		if !m.showAgenda && !m.showSettings && !m.showHelp && !m.showDrill {
			m.hover = m.cardAt(msg.X, msg.Y)
		}
		return m, nil

	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft || m.showAgenda || m.showSettings || m.showHelp || m.showDrill {
			return m, nil
		}
		i := m.cardAt(msg.X, msg.Y)
		if i < 0 {
			if m.inTodayPanel(msg.X, msg.Y) { // clicking the Today panel opens the full agenda, like "a"
				m.showAgenda, m.agendaLoad = true, true
				return m, loadAgendaCmd()
			}
			return m, nil
		}
		now := time.Now()
		if i == m.lastClick && now.Sub(m.lastClickAt) < 400*time.Millisecond {
			m.lastClick = -1 // consumed, so a third click starts fresh
			return m, m.launch(dashboardCards[i].tool)
		}
		m.cursor, m.lastClick, m.lastClickAt = i, i, now
		return m, nil

	case tea.MouseWheelMsg: // scroll the body when it is taller than the terminal
		if !m.showAgenda && !m.showSettings && !m.showHelp && !m.showDrill {
			d := 3
			if msg.Button == tea.MouseWheelUp {
				d = -3
			}
			m.scroll = min(max(m.effScroll()+d, 0), m.maxScroll())
		}
		return m, nil

	case tea.MouseMsg:
		return m, nil

	case tea.FocusMsg:
		// Coming back from another window (or a tool we launched): the data
		// is probably stale, so reload — but not on every focus flicker.
		if m.now.Sub(m.lastRefresh) > 5*time.Second {
			return m, m.startRefresh()
		}
		return m, nil

	case searchResultMsg:
		m.searchBusy, m.searchRan = false, true
		m.searchHits, m.searchCursor = msg.hits, 0
		m.searchTyping = len(msg.hits) == 0 // nothing to browse → keep typing
		if m.searchTyping {
			m.searchInput.Focus()
		}
		return m, nil

	case cardsLoadedMsg:
		m.health = healthIssues(time.Now())
		m.activity = msg.activity
		m.values = msg.values
		for i := range m.loaded {
			m.loaded[i] = true
		}
		m.loading = false
		m.lastRefresh = msg.at
		return m, nil

	case tickMsg:
		m.now = time.Time(msg)
		if m.now.Sub(m.lastRefresh) >= 30*time.Second {
			return m, tea.Batch(m.startRefresh(), tickEvery(time.Second))
		}
		return m, tickEvery(time.Second)

	case tea.KeyPressMsg:
		if m.themePicker.IsOpen() { // the "T" popup owns the keyboard while it is open
			if text := m.themePicker.Key(msg.String()); text != "" {
				m.actionMsg = text
			}
			return m, nil
		}
		if m.showSettings {
			return m.updateSettings(msg)
		}
		if m.showSearch {
			return m.updateSearch(msg)
		}
		if m.showDrill {
			// read-only popup: enter opens the tool, ctrl+c quits, anything else closes
			m.showDrill = false
			switch msg.String() {
			case "ctrl+c":
				return m, tea.Quit
			case "enter":
				return m, m.launch(dashboardCards[m.cursor].tool)
			}
			return m, nil
		}
		if m.showHelp {
			// any key closes the popup; ctrl+c still quits
			m.showHelp = false
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			return m, nil
		}
		switch msg.String() {
		case "?":
			m.showHelp = true
			return m, nil
		case "d", "space":
			if !m.showAgenda {
				m.showDrill = true
			}
			return m, nil
		case "/":
			if m.showAgenda {
				return m, nil
			}
			m.showSearch, m.searchTyping = true, true
			m.searchRan, m.searchHits, m.searchCursor = false, nil, 0
			m.searchInput.SetValue("")
			m.searchInput.Focus()
			return m, nil
		case "esc":
			m.showAgenda = false // esc never quits; q / ctrl+c do
			return m, nil
		case "ctrl+c", "q":
			return m, tea.Quit
		case "pgdown", "pgup":
			if !m.showAgenda {
				d := m.bodyAvail() - 2
				if msg.String() == "pgup" {
					d = -d
				}
				m.scroll = min(max(m.effScroll()+d, 0), m.maxScroll())
			}
			return m, nil
		case "j", "down":
			if !m.showAgenda {
				m.cursor = m.moveCursor(1, 0)
				m.scroll = m.scrollTo(m.cursor)
			}
			return m, nil
		case "k", "up":
			if !m.showAgenda {
				m.cursor = m.moveCursor(-1, 0)
				m.scroll = m.scrollTo(m.cursor)
			}
			return m, nil
		case "h", "left":
			if !m.showAgenda {
				m.cursor = m.moveCursor(0, -1)
				m.scroll = m.scrollTo(m.cursor)
			}
			return m, nil
		case "l", "right":
			if !m.showAgenda {
				m.cursor = m.moveCursor(0, 1)
				m.scroll = m.scrollTo(m.cursor)
			}
			return m, nil
		case "r":
			if m.showAgenda {
				m.agendaLoad = true
				return m, loadAgendaCmd()
			}
			return m, m.startRefresh()
		case "a":
			m.showAgenda = !m.showAgenda
			if m.showAgenda {
				m.agendaLoad = true
				return m, loadAgendaCmd()
			}
			return m, nil
		case "enter":
			if m.showAgenda {
				return m, nil
			}
			return m, m.launch(dashboardCards[m.cursor].tool)
		case "x":
			if m.showAgenda {
				return m, nil
			}
			card := dashboardCards[m.cursor]
			if card.action == nil || m.actionBusy {
				return m, nil
			}
			m.actionBusy = true
			m.actionMsg = ""
			return m, runQuickAction(card.action)
		case "s":
			if m.actionBusy {
				return m, nil
			}
			m.actionBusy = true
			m.syncFailed = nil
			m.actionMsg = syncStepLabel(0)
			return m, syncStepCmd(0)
		case "T": // theme picker with live preview; the choice is saved for every suite tool
			m.themePicker.Open()
			return m, nil
		case "L":
			if m.showAgenda {
				return m, nil
			}
			m.showSettings = true
			m.settingsMsg = ""
			m.settingsInput.SetValue("")
			m.settingsInput.Focus()
			m.settingsBusy = true
			return m, loadSettingsStatusCmd()
		}
		if !m.showAgenda {
			for i, c := range dashboardCards {
				if msg.String() == c.key {
					m.cursor = i
					return m, m.launch(c.tool)
				}
			}
		}

	case launchErrMsg:
		m.err = msg.err
		return m, m.startRefresh()

	case quickActionMsg:
		m.actionBusy = false
		if msg.err != nil {
			m.actionMsg = "✗ " + msg.err.Error()
		} else {
			m.actionMsg = "✓ " + msg.result
			return m, m.startRefresh()
		}
		return m, nil

	case syncStepMsg:
		if msg.err != nil {
			m.syncFailed = append(m.syncFailed, syncableTools[msg.idx]+" ("+msg.err.Error()+")")
		}
		next := msg.idx + 1
		if next < len(syncableTools) {
			m.actionMsg = syncStepLabel(next)
			return m, syncStepCmd(next)
		}
		m.actionBusy = false
		if len(m.syncFailed) > 0 {
			m.actionMsg = "✗ failed: " + strings.Join(m.syncFailed, ", ")
		} else {
			m.actionMsg = "✓ synced " + strings.Join(syncableTools, ", ")
		}
		return m, m.startRefresh()

	case agendaLoadedMsg:
		m.agendaLoad, m.agendaReady = false, true
		m.agendaAllDay = msg.allDay
		m.agendaTimed = msg.timed
		return m, nil
	}
	return m, nil
}

// agendaLoadedMsg carries the same calendar/task/timer merge that the
// standalone `agenda` command prints, computed off the UI goroutine (it
// shells out to three tools) so toggling the view never freezes input.
type agendaLoadedMsg struct{ allDay, timed []agendaItem }

func loadAgendaCmd() tea.Cmd {
	return func() tea.Msg {
		now := time.Now()
		allDay, timed := splitAgendaItems(buildAgendaItems(now))
		return agendaLoadedMsg{allDay: allDay, timed: timed}
	}
}

type quickActionMsg struct {
	result string
	err    error
}

func runQuickAction(action func() (string, error)) tea.Cmd {
	return func() tea.Msg {
		result, err := action()
		return quickActionMsg{result: result, err: err}
	}
}

type launchErrMsg struct{ err error }

// launch suspends the dashboard's terminal control, runs the target tool's
// TUI in the foreground, and resumes (and refreshes) the dashboard once it
// exits.
func (m dashboardModel) launch(tool string) tea.Cmd {
	if tool == "" {
		return nil
	}
	c := exec.Command(tool)
	return tea.ExecProcess(c, func(err error) tea.Msg {
		if err != nil {
			return launchErrMsg{fmt.Errorf("%s: %w", tool, err)}
		}
		return launchErrMsg{nil}
	})
}

// Dashboard status/chrome colors used to be hardcoded lipgloss.Color values
// tuned only for a dark terminal background (dashFg was plain white "255"
// with no background behind it in dashKeyStyle/summaryStyle — invisible on
// a light terminal theme). Switched to missionctl-core/theme's
// AdaptiveColor palette, same one the other seven tools in the suite
// already share, so the dashboard follows the terminal's light/dark mode
// like everything else does.
// cliOut is where CLI (non-TUI) commands print: lipgloss v2 styles always emit
// ANSI, so this strips/downsamples it for pipes and NO_COLOR like v1 did.
var cliOut = colorprofile.NewWriter(os.Stdout, os.Environ())

var (
	dashMuted, dashSubtle, dashErrColor, dashWarnColor, dashCriticalColor color.Color

	dashTitleStyle, dashTaglineStyle, dashRuleStyle, dashClockStyle, dashFootStyle lipgloss.Style
	dashKeyStyle, dashErrStyle, dashOKStyle, dashMutedStyle                        lipgloss.Style

	// checkMark/crossMark/dashMark/nameStyle: the ✓/✗/– status marks and
	// name-column width shared by doctor/install/update/license/settings'
	// per-tool status lines — previously redeclared identically in each of
	// those files.
	checkMark, crossMark, dashMark string
	nameStyle                      = lipgloss.NewStyle().Width(14)
)

func init() {
	refreshStyles()
	theme.OnChange(refreshStyles)
}

// refreshStyles builds every cached colour and style from the active theme (live theme switching).
func refreshStyles() {
	dashMuted, dashSubtle, dashErrColor, dashWarnColor, dashCriticalColor = theme.MutedV2, theme.SubtleV2, theme.RedV2, theme.AmberV2, theme.RedV2

	dashTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(theme.OnAccentV2).Background(theme.BlueV2).Padding(0, 2)
	dashTaglineStyle = lipgloss.NewStyle().Foreground(dashSubtle).Italic(true)
	dashRuleStyle = lipgloss.NewStyle().Foreground(dashSubtle)
	dashClockStyle = lipgloss.NewStyle().Foreground(dashMuted)
	dashFootStyle = lipgloss.NewStyle().Foreground(dashSubtle)
	dashKeyStyle = lipgloss.NewStyle().Foreground(theme.AmberV2).Bold(true)
	dashErrStyle = lipgloss.NewStyle().Foreground(dashErrColor).Bold(true)
	dashOKStyle = lipgloss.NewStyle().Foreground(theme.GreenV2).Bold(true)
	dashMutedStyle = lipgloss.NewStyle().Foreground(dashMuted)
	checkMark = dashOKStyle.Render("✓")
	crossMark = dashErrStyle.Render("✗")
	dashMark = lipgloss.NewStyle().Foreground(dashSubtle).Render("–")
}

const (
	rowIndent = "  "
	cardGap   = "   "
	minCardW  = 24
	maxCardW  = 60
)

// colsFor is how many card columns fit: 1 below 70 cells, 2 up to 119, 3 from 120.
func colsFor(width int) int {
	switch {
	case width < 70:
		return 1
	case width < 120:
		return 2
	}
	return 3
}

// cardWidthFor splits the width into cols cards (with gaps and the row indent),
// clamped to [minCardW, maxCardW] — beyond the cap the grid is centered instead
// of stretched.
func cardWidthFor(width, cols int) int {
	w := (width - len(rowIndent) - len(cardGap)*(cols-1)) / cols
	return min(max(w, minCardW), maxCardW)
}

// gridLeftFor is the left margin: centers a capped grid, never less than the indent.
func gridLeftFor(width, cols, w int) int {
	return max((width-(cols*w+len(cardGap)*(cols-1)))/2, len(rowIndent))
}

func (m dashboardModel) cols() int      { return colsFor(m.width) }
func (m dashboardModel) cardWidth() int { return cardWidthFor(m.width, m.cols()) }
func (m dashboardModel) gridLeft() int  { return gridLeftFor(m.width, m.cols(), m.cardWidth()) }

// cardBorderColor: borders are neutral so that colour means something — amber
// or red only when a card needs attention (urgency wins over everything else),
// the accent for the selected card, otherwise a quiet gray.
func cardBorderColor(u urgencyLevel, selected bool) color.Color {
	switch {
	case u == urgencyCritical:
		return dashCriticalColor
	case u == urgencyWarn:
		return dashWarnColor
	case selected:
		return theme.BlueV2
	}
	return dashSubtle
}

// cardAt maps a terminal cell to the card drawn there (-1 for none), using the
// same layout gridContent produces: a 4-line header block, then rows of
// cols() cards, centered at gridLeft(), each row as tall as its tallest card.
func (m dashboardModel) cardAt(x, y int) int {
	const gridTop = 4 // blank, banner, rule, blank
	left := m.gridLeft()
	y += m.effScroll()
	top := gridTop
	for _, row := range m.layoutRows() {
		h, x0 := 0, left
		for _, i := range row {
			h = max(h, lipgloss.Height(m.renderCard(i)))
		}
		if y >= top && y < top+h {
			for _, i := range row {
				w := m.cardWidthOf(i)
				if x >= x0 && x < x0+w {
					return i
				}
				x0 += w + len(cardGap)
			}
			return -1
		}
		top += h
	}
	return -1
}

// inTodayPanel reports whether the terminal cell (x, y) lies on the "Today" panel under the cards
// (same geometry as gridBody: header block, card rows, one blank line, then the panels).
func (m dashboardModel) inTodayPanel(x, y int) bool {
	if m.showAgenda {
		return false
	}
	cardsH := 0
	for _, row := range m.layoutRows() {
		rowH := 0
		for _, i := range row {
			rowH = max(rowH, lipgloss.Height(m.renderCard(i)))
		}
		cardsH += rowH
	}
	h := todayPanelHeight(m.height, cardsH, m.cols())
	if h == 0 && m.cols() >= 2 && m.height > 0 {
		h = 8
	}
	if h <= 0 {
		return false
	}
	total := m.cols()*m.cardWidth() + len(cardGap)*(m.cols()-1)
	lw := (total - 1) / 2
	top := 4 + cardsH + 1
	y += m.effScroll()
	return x >= m.gridLeft() && x < m.gridLeft()+lw && y >= top && y < top+h
}

// wide cards (postctl) span two grid slots.
func (c dashboardCard) wide() bool { return c.tool == "postctl" }

func (m dashboardModel) wideSpan() int { return min(2, m.cols()) }

// layoutRows groups card indices into grid rows of cols() slots; a wide card
// takes wideSpan() slots and shares a row with the cards before it if it fits.
func (m dashboardModel) layoutRows() [][]int {
	var rows [][]int
	var cur []int
	used := 0
	flush := func() {
		if len(cur) > 0 {
			rows = append(rows, cur)
			cur, used = nil, 0
		}
	}
	for i, c := range dashboardCards {
		span := 1
		if c.wide() {
			span = m.wideSpan()
		}
		if used+span > m.cols() {
			flush()
		}
		cur = append(cur, i)
		used += span
		if used == m.cols() {
			flush()
		}
	}
	flush()
	return rows
}

func (m dashboardModel) cardWidthOf(i int) int {
	if dashboardCards[i].wide() {
		n := m.wideSpan()
		return n*m.cardWidth() + len(cardGap)*(n-1)
	}
	return m.cardWidth()
}

// moveCursor moves by rows (dr) or within a row (dc), keeping the column
// where the target row is long enough.
func (m dashboardModel) moveCursor(dr, dc int) int {
	rows := m.layoutRows()
	for r, row := range rows {
		for c, i := range row {
			if i != m.cursor {
				continue
			}
			if dc != 0 {
				if c+dc >= 0 && c+dc < len(row) {
					return row[c+dc]
				}
				return m.cursor
			}
			if r+dr >= 0 && r+dr < len(rows) {
				t := rows[r+dr]
				return t[min(c, len(t)-1)]
			}
		}
	}
	return m.cursor
}

func (m dashboardModel) renderCard(i int) string {
	c := dashboardCards[i]
	if c.wide() {
		return m.renderWideCard(i)
	}
	w := m.cardWidth()
	// lipgloss v2: Width() includes the border (2) and the Padding(0,1) (2),
	// so the usable interior is w-4 — sizing content to w-2 wrapped the key
	// badge and any full-width line onto an extra row.
	inner := w - 4
	selected := i == m.cursor

	border := lipgloss.RoundedBorder()
	borderColor := cardBorderColor(m.values[i].urgency, selected)
	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(c.color) // the card's own colour lives on the title only
	if selected {
		border = lipgloss.ThickBorder()
		titleStyle = titleStyle.Underline(true)
	} else if i == m.hover {
		border = lipgloss.DoubleBorder()
	}

	keyBadge := ""
	if c.key != "" {
		keyBadge = lipgloss.NewStyle().Foreground(dashSubtle).Render("[" + c.key + "]")
	}
	head := lipgloss.JoinHorizontal(lipgloss.Top,
		titleStyle.Render(c.icon+" "+c.label),
	)
	headLine := lipgloss.NewStyle().Width(inner).Render(head)
	// right-pad so the key badge lands flush right within the card interior
	pad := (inner) - lipgloss.Width(head) - lipgloss.Width(keyBadge)
	if pad < 1 {
		pad = 1
	}
	headLine = head + strings.Repeat(" ", pad) + keyBadge

	// Status values are "summary\ndetail" — a second line of specifics (the
	// actual overdue task's title, the next event, who's over budget) added
	// alongside the one-line counts already there. Styled dimmer than the
	// summary so the at-a-glance number stays the visual anchor.
	value := m.values[i]
	if !m.loaded[i] {
		value.text = "– loading…"
	}
	summaryLine, detailLine, _ := strings.Cut(value.text, "\n")

	// No Foreground set here on purpose — this is the primary card value
	// text and should inherit the terminal's own default foreground, which
	// is readable against that terminal's background by definition. The
	// old hardcoded white ("255") broke exactly this on light themes.
	summaryStyle := lipgloss.NewStyle().Width(inner)
	if summaryLine == "" || strings.HasPrefix(summaryLine, "–") {
		summaryStyle = summaryStyle.Foreground(dashSubtle)
	}
	valueBlock := summaryStyle.Render(truncate(summaryLine, inner))
	// Always emit a second line (blank if there's no detail) so every card
	// is the same height — cards without one used to make lipgloss.JoinHorizontal
	// misalign that row's bottom borders against its taller row-mate.
	detailLine = withSpark(detailLine, value.spark, inner)
	if detailLine != "" {
		detailStyle := lipgloss.NewStyle().Foreground(dashSubtle).Width(inner)
		valueBlock += "\n" + detailStyle.Render(truncate(detailLine, inner))
	} else {
		valueBlock += "\n"
	}

	if age := syncAge(c.tool); age != "" {
		ageStyle := lipgloss.NewStyle().Foreground(dashSubtle).Width(inner)
		valueBlock += "\n" + ageStyle.Render(truncate("synced "+age, inner))
	}

	body := headLine + "\n" + valueBlock

	box := lipgloss.NewStyle().
		Border(border).
		BorderForeground(borderColor).
		Padding(0, 1).
		Width(w)
	if m.forceH > 0 {
		box = box.Height(m.forceH)
	}

	return box.Render(body)
}

// truncate cuts s to at most max display columns, appending "…". Trims by
// display width (lipgloss.Width), not rune count — a wide character (an
// emoji, CJK) can make a string exceed max columns despite having fewer
// runes than max, which a rune-count-only check would miss and return the
// untruncated string, silently overflowing whatever fixed-width box it's
// meant to fit (found via a note title with an emoji making its dashboard
// card one line taller than its row-mates).
func truncate(s string, max int) string {
	if lipgloss.Width(s) <= max {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && lipgloss.Width(string(r))+1 > max {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// renderHeader draws the full-width MISSIONCTL banner: badge + tagline on
// the left, live clock flush right, and a rule underneath. The tagline is
// dropped first if the terminal is too narrow to fit everything.
func (m dashboardModel) renderHeader() string {
	w := m.width
	if w < 40 {
		w = 40
	}
	contentW := w - len(rowIndent)

	badge := dashTitleStyle.Render("🛰  MISSIONCTL")
	tagline := dashTaglineStyle.Render("mission control for your terminal")
	clock := dashClockStyle.Render(m.now.Format("Mon 02 Jan · 15:04:05"))

	left := badge + "  " + tagline
	gap := contentW - lipgloss.Width(left) - lipgloss.Width(clock)
	if gap < 1 {
		left = badge // not enough room — drop the tagline first
		gap = contentW - lipgloss.Width(left) - lipgloss.Width(clock)
	}
	if gap < 1 {
		gap = 1
	}

	line := rowIndent + left + strings.Repeat(" ", gap) + clock
	rule := rowIndent + dashRuleStyle.Render(strings.Repeat("─", contentW))
	return line + "\n" + rule
}

// renderAgenda draws the merged calendar/task/timer timeline in place of the
// card grid, reusing the same data buildAgendaItems/splitAgendaItems produce
// for the standalone `agenda` command.
func (m dashboardModel) renderAgenda() string {
	if m.agendaLoad {
		return rowIndent + dashMutedStyle.Render("loading agenda…") + "\n"
	}

	var b strings.Builder
	timeStyle := lipgloss.NewStyle().Foreground(dashMuted).Width(6)

	if len(m.agendaAllDay) == 0 && len(m.agendaTimed) == 0 {
		b.WriteString(rowIndent + dashMutedStyle.Render("Nothing scheduled today.") + "\n")
		return b.String()
	}

	printItem := func(it agendaItem, timeLabel string) {
		iconStyle := lipgloss.NewStyle().Foreground(it.color)
		line := fmt.Sprintf("%s %s  %s", timeStyle.Render(timeLabel), iconStyle.Render(it.icon), it.text)
		b.WriteString(rowIndent + line + "\n")
	}
	for _, it := range m.agendaAllDay {
		printItem(it, "")
	}
	for _, it := range m.agendaTimed {
		printItem(it, it.when.Format("15:04"))
	}
	return b.String()
}

func (m dashboardModel) View() tea.View {
	content := m.viewContent()
	if m.themePicker.IsOpen() { // not dimmed: the live preview behind the popup is the point
		content = overlay.Center(content, m.themePicker.View(), m.width, m.height, 0)
	}
	v := tea.NewView(content)
	// v1's WithAltScreen/WithMouseCellMotion Program options are per-View fields in v2.
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.ReportFocus = true // FocusMsg → reload stale data when the window regains focus
	return v
}

func (m dashboardModel) viewContent() string {
	if m.showSettings {
		return m.renderSettings()
	}
	if m.showSearch {
		return m.renderSearch()
	}
	if m.showHelp {
		return overlay.Center(m.gridContent(), m.renderHelpPopup(), m.width, m.height, 0)
	}
	if m.showDrill {
		return overlay.CenterDim(m.gridContent(), m.renderDrillPopup(), m.width, m.height, 0)
	}
	return m.gridContent()
}

const drillMaxItems = 12

// renderDrillPopup lists the selected card's items — the same data the card
// was built from, no second fetch — so you can look before jumping in.
func (m dashboardModel) renderDrillPopup() string {
	c := dashboardCards[m.cursor]
	w := min(max(m.width-10, 30), 60)
	title := lipgloss.NewStyle().Bold(true).Foreground(c.color).Render(c.icon + " " + c.label)

	var lines []string
	switch {
	case !m.loaded[m.cursor]:
		lines = []string{dashMutedStyle.Render("loading…")}
	default:
		v := m.values[m.cursor]
		summary, _, _ := strings.Cut(v.text, "\n")
		lines = append(lines, truncate(summary, w), "")
		for i, it := range v.items {
			if i == drillMaxItems {
				lines = append(lines, dashMutedStyle.Render(fmt.Sprintf("…and %d more", len(v.items)-drillMaxItems)))
				break
			}
			lines = append(lines, truncate(it, w))
		}
		if len(v.items) == 0 {
			lines = append(lines, dashMutedStyle.Render("no item list for this card"))
		}
	}
	foot := fmt.Sprintf("%s open %s   %s close", dashKeyStyle.Render("enter"), c.tool, dashKeyStyle.Render("esc"))
	body := title + "\n\n" + strings.Join(lines, "\n") + "\n\n" + dashFootStyle.Render(foot)
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(c.color).Padding(1, 2).Render(body)
}

func (m dashboardModel) renderHelpPopup() string {
	h := keymap.Bare().
		Section("Navigate").
		Row("↑↓←→ / hjkl", "move between cards").
		Row("PgUp / PgDn / wheel", "scroll when the terminal is small").
		Row("1-9, 0, i, e, w, c, p", "open that tool (0 = investctl, i = invoicectl, e = receiptctl, w = budgetctl balances, c = rolodexctl, p = postctl)").
		Row("enter", "open the selected tool").
		Row("d / space", "peek: list the card's items without leaving").
		Row("click / double-click", "select / open a card; click Today for the agenda").
		Section("Act").
		Row("x", "quick action on the card (complete task, stop timer, check habit)").
		Row("s", "sync all tools").
		Row("r", "reload now (auto every 30s and on window focus)").
		Row("a", "today's agenda").
		Row("/", "search across all tools").
		Row("L", "license settings").
		Row("T", "colour theme picker with live preview (saved for the whole suite)").
		Section("Other").
		Row("?", "this help").
		Row("q", "quit")
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).BorderForeground(dashSubtle).
		Padding(1, 2).Render(h.String())
}

// bodyAvail is the number of body lines that fit above the 4 pinned lines (blank, error, status, footer).
func (m dashboardModel) bodyAvail() int { return m.height - 4 }

type bodyKey struct {
	gen, width, height, cursor int
	agenda                     bool
}

type bodyCache struct {
	key  bodyKey
	text string
	ok   bool
}

// gridBody is header + cards + Today panels (or the agenda), before scrolling. It is memoized per
// message generation, so a burst of wheel events renders the grid once.
func (m dashboardModel) gridBody() string {
	if m.body == nil {
		return m.buildGridBody()
	}
	k := bodyKey{m.gen, m.width, m.height, m.cursor, m.showAgenda}
	if !m.body.ok || m.body.key != k {
		m.body.text, m.body.key, m.body.ok = m.buildGridBody(), k, true
	}
	return m.body.text
}

func (m dashboardModel) buildGridBody() string {
	var b strings.Builder

	b.WriteString("\n" + m.renderHeader() + "\n\n")

	if m.showAgenda {
		b.WriteString(m.renderAgenda())
	} else if m.allUnconfigured() {
		b.WriteString(m.renderWelcome())
	} else {
		// grid: m.cols() cards per row (1/2/3 by width), centered at gridLeft()
		cols, left := m.cols(), strings.Repeat(" ", m.gridLeft())
		cardsH := 0
		for _, row := range m.layoutRows() {
			var cells []string
			rowH := 0
			for _, i := range row {
				rowH = max(rowH, lipgloss.Height(m.renderCard(i)))
			}
			mm := m
			mm.forceH = rowH
			for col, i := range row {
				if col > 0 {
					cells = append(cells, cardGap)
				}
				cells = append(cells, mm.renderCard(i))
			}
			rowBlock := lipgloss.JoinHorizontal(lipgloss.Top, cells...)
			for _, l := range strings.Split(rowBlock, "\n") {
				b.WriteString(left + l + "\n")
				cardsH++
			}
		}
		h := todayPanelHeight(m.height, cardsH, cols)
		if h == 0 && cols >= 2 && m.height > 0 {
			h = 8 // too small to fit everything: keep the panels and scroll instead
		}
		if h > 0 {
			b.WriteString("\n" + m.renderTodayPanels(h, left) + "\n")
		}
	}
	return b.String()
}

// allUnconfigured reports a fresh setup: every card has loaded and none of the
// tools answers (not installed, or no database yet). A quiet day is not this:
// installed tools with nothing due still show their normal cards.
func (m dashboardModel) allUnconfigured() bool {
	if len(m.values) == 0 || len(m.values) != len(m.loaded) {
		return false
	}
	for i, v := range m.values {
		if !m.loaded[i] || !strings.HasPrefix(v.text, "–  not configured") {
			return false
		}
	}
	return true
}

// renderWelcome replaces the empty card grid on a fresh install with the first steps.
func (m dashboardModel) renderWelcome() string {
	pad := strings.Repeat(" ", max(2, m.gridLeft()))
	lines := []string{
		"Welcome to missionctl",
		"",
		"No tool is set up yet (none installed, or none has a database). Three steps:",
		"",
		"  1  Install the tools you want:   brew install aeon022/tap/taskctl aeon022/tap/habctl",
		"  2  Add something to one of them:  taskctl add \"My first task\"",
		"  3  Come back here: this screen fills with cards. T picks a theme, ? shows all keys.",
		"",
		"Run `missionctl doctor` to see which tools are installed.",
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(pad + l + "\n")
	}
	return b.String()
}

// maxScroll is how far the body can scroll (0 when it fits).
func (m dashboardModel) maxScroll() int {
	if m.height <= 0 {
		return 0
	}
	n := strings.Count(m.gridBody(), "\n")
	return max(n-m.bodyAvail(), 0)
}

func (m dashboardModel) effScroll() int { return min(max(m.scroll, 0), m.maxScroll()) }

// scrollTo keeps card i fully visible (as far as the window allows).
func (m dashboardModel) scrollTo(i int) int {
	const gridTop = 4
	top := gridTop
	for _, row := range m.layoutRows() {
		h := 0
		for _, c := range row {
			h = max(h, lipgloss.Height(m.renderCard(c)))
		}
		for _, c := range row {
			if c == i {
				sc := m.effScroll()
				if top < sc {
					sc = top - 1
				} else if top+h > sc+m.bodyAvail() {
					sc = top + h - m.bodyAvail()
				}
				return min(max(sc, 0), m.maxScroll())
			}
		}
		top += h
	}
	return m.effScroll()
}

func (m dashboardModel) gridContent() string {
	var b strings.Builder
	body := m.gridBody()
	if m.height > 0 {
		if lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n"); len(lines) > m.bodyAvail() {
			sc := m.effScroll()
			body = strings.Join(lines[sc:sc+m.bodyAvail()], "\n") + "\n"
		}
	}
	b.WriteString(body)

	b.WriteString("\n")
	// Both lines below are written unconditionally (blank when there's
	// nothing to show) so the view's total line count never changes
	// between frames. It used to skip the line entirely when m.err/
	// m.actionMsg was empty, which shrank the frame — with
	// tea.WithAltScreen(), bubbletea only repaints as many lines as the
	// *current* frame has, so a shorter frame left a stale line from the
	// previous, taller one sitting just below the new footer (looked like
	// a duplicated key bar).
	errLine := ""
	if m.err != nil {
		errLine = dashErrStyle.Render("⚠ last launch failed: " + m.err.Error())
	} else if hl := healthLine(m.health); hl != "" {
		errLine = lipgloss.NewStyle().Foreground(dashWarnColor).Render(truncate(hl, max(m.width-len(rowIndent)-1, 20)))
	}
	b.WriteString(rowIndent + errLine + "\n")

	statusLine := ""
	if m.actionBusy {
		busyLabel := m.actionMsg
		if busyLabel == "" {
			busyLabel = "running…"
		}
		statusLine = dashMutedStyle.Render(busyLabel)
	} else if m.actionMsg != "" {
		style := dashOKStyle
		if strings.HasPrefix(m.actionMsg, "✗") {
			style = dashErrStyle
		}
		statusLine = style.Render(m.actionMsg)
	}
	b.WriteString(rowIndent + statusLine + "\n")

	// Pin the footer to the bottom of the screen instead of letting it
	// glue itself right under a short grid — pad the body out to the
	// terminal height first.
	if m.height > 0 {
		for lines := strings.Count(b.String(), "\n"); lines < m.height-1; lines++ {
			b.WriteString("\n")
		}
	}

	var footer string
	if m.showAgenda {
		footer = fmt.Sprintf(
			"%s dashboard  %s reload  %s quit",
			dashKeyStyle.Render("a"),
			dashKeyStyle.Render("r"),
			dashKeyStyle.Render("q"),
		)
	} else {
		xHint := ""
		if dashboardCards[m.cursor].action != nil {
			xHint = fmt.Sprintf("  %s quick action", dashKeyStyle.Render("x"))
		}
		loadHint := ""
		if m.loading {
			loadHint = "  " + dashMutedStyle.Render("↻ refreshing…")
		}
		footer = fmt.Sprintf(
			"%s move  %s open  %s peek%s  %s search  %s sync  %s agenda  %s theme  %s help  %s quit",
			dashKeyStyle.Render("↑↓←→"), dashKeyStyle.Render("enter"), dashKeyStyle.Render("d"), xHint,
			dashKeyStyle.Render("/"), dashKeyStyle.Render("s"), dashKeyStyle.Render("a"), dashKeyStyle.Render("T"),
			dashKeyStyle.Render("?"), dashKeyStyle.Render("q"),
		) + loadHint
	}
	b.WriteString(rowIndent + dashFootStyle.Render(footer) + "\n")

	return b.String()
}

func runDashboard(_ *cobra.Command, _ []string) error {
	p := tea.NewProgram(newDashboardModel())
	_, err := p.Run()
	return err
}

// ── cross-tool search ─────────────────────────────────────────────────────────

type searchResultMsg struct{ hits []SearchHit }

func runSearchCmd(q string) tea.Cmd {
	return func() tea.Msg {
		return searchResultMsg{hits: searchAll(context.Background(), q, 5, time.Now())}
	}
}

func (m dashboardModel) updateSearch(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if key == "esc" {
		m.showSearch = false
		m.searchInput.Blur()
		return m, nil
	}
	if m.searchTyping {
		switch key {
		case "enter":
			q := strings.TrimSpace(m.searchInput.Value())
			if q == "" || m.searchBusy {
				return m, nil
			}
			m.searchBusy = true
			return m, runSearchCmd(q)
		case "down":
			if len(m.searchHits) > 0 {
				m.searchTyping = false
				m.searchInput.Blur()
			}
			return m, nil
		}
		var cmd tea.Cmd
		m.searchInput, cmd = m.searchInput.Update(msg)
		return m, cmd
	}
	// browsing results
	switch key {
	case "j", "down":
		if m.searchCursor < len(m.searchHits)-1 {
			m.searchCursor++
		}
	case "k", "up":
		if m.searchCursor > 0 {
			m.searchCursor--
		} else {
			m.searchTyping = true
			return m, m.searchInput.Focus()
		}
	case "/", "tab":
		m.searchTyping = true
		return m, m.searchInput.Focus()
	case "enter":
		if m.searchCursor < len(m.searchHits) {
			m.showSearch = false
			return m, m.launch(m.searchHits[m.searchCursor].Tool)
		}
	}
	return m, nil
}

func (m dashboardModel) renderSearch() string {
	var b strings.Builder
	b.WriteString("\n" + m.renderHeader() + "\n\n")
	b.WriteString(rowIndent + dashKeyStyle.Render("/ ") + m.searchInput.View() + "\n\n")
	switch {
	case m.searchBusy:
		b.WriteString(rowIndent + dashMutedStyle.Render("searching…") + "\n")
	case m.searchRan && len(m.searchHits) == 0:
		b.WriteString(rowIndent + dashMutedStyle.Render("Nothing found.") + "\n")
	default:
		last := ""
		for i, h := range m.searchHits {
			if h.Tool != last {
				b.WriteString("\n" + rowIndent + h.Icon + " " + dashKeyStyle.Render(h.Tool) + "\n")
				last = h.Tool
			}
			line := truncate(h.Title, max(m.width-16, 20))
			if h.When != "" {
				line += dashMutedStyle.Render("  " + h.When)
			}
			if h.Snippet != "" {
				line += dashMutedStyle.Render("  …" + truncate(h.Snippet, max(m.width/3, 12)) + "…")
			}
			prefix := "    "
			if !m.searchTyping && i == m.searchCursor {
				prefix = "  ▸ "
				line = lipgloss.NewStyle().Bold(true).Render(line)
			}
			b.WriteString(rowIndent + prefix + line + "\n")
		}
	}
	if m.height > 0 {
		for lines := strings.Count(b.String(), "\n"); lines < m.height-2; lines++ {
			b.WriteString("\n")
		}
	}
	foot := fmt.Sprintf("%s search  %s results  %s open tool  %s back",
		dashKeyStyle.Render("enter"), dashKeyStyle.Render("↑↓"), dashKeyStyle.Render("enter"), dashKeyStyle.Render("esc"))
	b.WriteString(rowIndent + dashFootStyle.Render(foot) + "\n")
	return b.String()
}

// ── Today panel: agenda + recent activity under the cards ────────────────────

// todayPanelHeight is the height of the Today panels, 0 when they don't fit.
// Fixed rows around the card block: 4 header lines, 1 blank above the panels,
// 3 below (blank, error, status) and the footer — i.e. 8 + cards + panels.
// Hidden on single-column (narrow) terminals and when fewer than 10 rows are free.
func todayPanelHeight(height, cardsH, cols int) int {
	if cols < 2 || height <= 0 {
		return 0
	}
	room := height - 8 - cardsH
	if room < 10 {
		return 0
	}
	return min(room-1, 14)
}

// activityLines formats the n most recent events, newest first.
func activityLines(evs []activity.Event, n int) []string {
	var out []string
	for i := len(evs) - 1; i >= 0 && len(out) < n; i-- {
		e := evs[i]
		out = append(out, fmt.Sprintf("%s  %-9s %-10s %s", dashMutedStyle.Render(e.Time.Format("15:04")), e.Tool, e.Action, e.Title))
	}
	return out
}

// agendaLines is the Today panel's left side: all-day items, then timed ones.
func agendaLines(allDay, timed []agendaItem, ready bool) []string {
	if !ready {
		return []string{dashMutedStyle.Render("loading…")}
	}
	if len(allDay)+len(timed) == 0 {
		return []string{dashMutedStyle.Render("Nothing scheduled today.")}
	}
	var out []string
	for _, it := range allDay {
		out = append(out, "       "+lipgloss.NewStyle().Foreground(it.color).Render(it.icon)+" "+it.text)
	}
	for _, it := range timed {
		out = append(out, dashMutedStyle.Render(it.when.Format("15:04"))+"  "+lipgloss.NewStyle().Foreground(it.color).Render(it.icon)+" "+it.text)
	}
	return out
}

// renderTodayPanels draws "Today" (agenda) beside "Recent activity", together as
// wide as the card grid, h rows tall.
func (m dashboardModel) renderTodayPanels(h int, left string) string {
	total := m.cols()*m.cardWidth() + len(cardGap)*(m.cols()-1)
	lw := (total - 1) / 2
	rw := total - 1 - lw
	agenda := strings.Join(agendaLines(m.agendaAllDay, m.agendaTimed, m.agendaReady), "\n")
	act := activityLines(m.activity, h-2)
	if len(act) == 0 {
		act = []string{dashMutedStyle.Render("Nothing logged yet — see `missionctl log`")}
	}
	row := lipgloss.JoinHorizontal(lipgloss.Top,
		ui.Panel(lw, h, "Today", agenda, false), " ",
		ui.Panel(rw, h, "Recent activity", strings.Join(act, "\n"), false))
	lines := strings.Split(row, "\n")
	for i := range lines {
		lines[i] = left + lines[i]
	}
	return strings.Join(lines, "\n")
}
