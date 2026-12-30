package cmd

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// A trackpad sends many events, some of them sideways: one line each, and sideways ones must not move.
func TestDashboardWheel(t *testing.T) {
	var m tea.Model = newDashboardModel()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 101, Height: 40})
	wheel := func(b tea.MouseButton) int {
		m, _ = m.Update(tea.MouseWheelMsg{Button: b})
		return m.(dashboardModel).scroll
	}
	for i, want := range []struct {
		button tea.MouseButton
		scroll int
	}{{tea.MouseWheelDown, 1}, {tea.MouseWheelDown, 2}, {tea.MouseWheelLeft, 2}, {tea.MouseWheelRight, 2}, {tea.MouseWheelUp, 1}} {
		if got := wheel(want.button); got != want.scroll {
			t.Fatalf("event %d (%v): scroll %d, want %d", i, want.button, got, want.scroll)
		}
	}
}
