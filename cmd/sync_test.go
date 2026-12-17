package cmd

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSyncOne(t *testing.T) {
	dir := t.TempDir()
	oldDir, oldRun := syncStateDir, syncRun
	defer func() { syncStateDir, syncRun = oldDir, oldRun }()
	syncStateDir = func() string { return dir }

	// two callers at once: the tool runs once, both get its outcome
	var calls atomic.Int32
	syncRun = func(string) ([]byte, error) {
		calls.Add(1)
		time.Sleep(200 * time.Millisecond)
		return []byte("Synced 5\n"), nil
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = syncOne("mailctl", 0) }()
		time.Sleep(20 * time.Millisecond)
	}
	wg.Wait()
	if calls.Load() != 1 || errs[0] != nil || errs[1] != nil {
		t.Fatalf("concurrent: calls=%d errs=%v, want 1 call, no errors", calls.Load(), errs)
	}
	okAt := loadSyncStatus()["mailctl"].LastOK
	if okAt.IsZero() {
		t.Fatal("successful sync did not record last_ok")
	}

	// max-age: a fresh success is not synced again
	if err := syncOne("mailctl", time.Minute); err != nil || calls.Load() != 1 {
		t.Fatalf("max-age: calls=%d err=%v, want skip", calls.Load(), err)
	}

	// failure: last output line becomes the error, last_ok is kept
	syncRun = func(string) ([]byte, error) {
		return []byte("x\nMail.app not responding\n"), errors.New("exit status 1")
	}
	err := syncOne("mailctl", 0)
	r := loadSyncStatus()["mailctl"]
	if err == nil || err.Error() != "Mail.app not responding" || r.OK || r.Err != "Mail.app not responding" || !r.LastOK.Equal(okAt) {
		t.Fatalf("failure: err=%v status=%+v", err, r)
	}
}

func TestLastLinePrefersCobraError(t *testing.T) {
	out := []byte("Error: osascript: Mail got an error: timed out\nUsage:\n  mailctl sync [flags]\n\nGlobal Flags:\n      --json   Output as JSON\n")
	if got := lastLine(out); got != "Error: osascript: Mail got an error: timed out" {
		t.Fatalf("got %q", got)
	}
	if got := lastLine([]byte("first\nlast\n")); got != "last" {
		t.Fatalf("got %q", got)
	}
}
