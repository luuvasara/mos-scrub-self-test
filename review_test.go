package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A test of the same hour that was in the log before the start is not the new one's result.
func TestOlderTestOfTheSameHour(t *testing.T) {
	s := newServer(t)
	old := ataEntry(1, 0, 1000, "Completed without error") // the made-up drive is at hour 1000
	s.disks["sda"] = &drive{serial: "S1", log: []string{old}}
	s.save(shorts)
	s.tick()
	s.disks["sda"].running = false
	s.clock = s.clock.Add(30 * time.Minute)
	s.tick()
	if len(s.sent) != 1 || !strings.Contains(s.sent[0], "recorded no result") {
		t.Errorf("sent %q", s.sent)
	}
}

func TestNewTestOfTheSameHour(t *testing.T) {
	s := newServer(t)
	old := ataEntry(1, 0, 1000, "Completed without error")
	s.disks["sda"] = &drive{serial: "S1", log: []string{old}}
	s.save(shorts)
	s.tick()
	s.disks["sda"].running, s.disks["sda"].log = false, []string{old, old}
	s.clock = s.clock.Add(30 * time.Minute)
	s.tick()
	if len(s.sent) != 0 || s.state().Job != nil {
		t.Errorf("sent %q, job %v", s.sent, s.state().Job)
	}
}

// The power goes while the tool is being called: the start is on the drive already.
func TestStartIsKeptBeforeTheTool(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	s.save(scrubs)
	seen := false
	run = func(ctx context.Context, name string, args ...string) ([]byte, int, error) {
		if name == "zpool" && args[0] == "scrub" {
			st := s.state()
			seen = st.Job != nil && !st.Last["scrub:tank"].IsZero()
		}
		return s.run(ctx, name, args...)
	}
	s.tick()
	if !seen {
		t.Error("the last start was not written with the job")
	}
}

func TestMissedAfterTheClockWasSetBack(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	s.save(scrubs)
	s.clock = s.clock.AddDate(2, 0, 0) // a wrong clock at the first run
	s.tick()
	s.pools["tank"] = cleanAt
	// Set back, and next seen at noon: in the window the date would be taken anew anyway.
	s.clock = s.clock.AddDate(-2, 0, 0).Add(10 * time.Hour)
	s.tick()
	s.clock = s.clock.AddDate(0, 0, 70)
	s.tick()
	if s.state().Note["missed"] == "" {
		t.Errorf("no missed night, last seen %s", s.state().Window)
	}
}

func TestButtonRespectsTheSwitchOff(t *testing.T) {
	s := newServer(t)
	s.disks["sda"] = &drive{serial: "S1"} // a short test takes it 2 minutes
	s.write(powerFile, `{"enabled":true,"days":{"mon":{"off":"02:01"}}}`)
	s.save(allOff)
	err := startNow(context.Background(), "test-short", "S1")
	if err == nil || !strings.Contains(err.Error(), "switches off at 02:01") || len(s.started()) != 0 {
		t.Errorf("%v %q", err, s.started())
	}
}

// Saving again after MOS did not take the cron list asks it again.
func TestCronIsToldAgain(t *testing.T) {
	s := newServer(t)
	if err := writeCron(true); err != nil {
		t.Fatal(err)
	}
	s.calls = nil
	if err := writeCron(true); err != nil || !slices.Contains(s.calls, cronUpdate+" ") {
		t.Errorf("%v %q", err, s.calls)
	}
}

// A program that the kill does not end, as one stuck in the kernel.
func TestProgramThatCannotBeEnded(t *testing.T) {
	dir, proc, limit, reap, oldKill, oldWait := runDir, procDir, runLimit, reapLimit, kill, wait
	release := make(chan struct{})
	var stuck *exec.Cmd
	t.Cleanup(func() {
		close(release)
		if stuck != nil {
			if err := stuck.Process.Kill(); err != nil {
				t.Log(err)
			}
		}
		runDir, procDir, runLimit, reapLimit, kill, wait = dir, proc, limit, reap, oldKill, oldWait
	})
	runDir, procDir = t.TempDir(), "/proc"
	runLimit, reapLimit = 100*time.Millisecond, 100*time.Millisecond
	kill = func(c *exec.Cmd) error { stuck = c; return nil }
	wait = func(*exec.Cmd) error { <-release; return nil }
	began := time.Now()
	if _, _, err := execRun(context.Background(), "sleep", "60"); err == nil || time.Since(began) > 10*time.Second {
		t.Fatal(err, time.Since(began))
	}
	if _, _, err := execRun(context.Background(), "sleep", "60"); err == nil || !strings.Contains(err.Error(), "still not ended") {
		t.Error("started again:", err)
	}
	// control: once it is gone, the same command runs
	notes, err := filepath.Glob(filepath.Join(runDir, "stuck-*"))
	if err != nil || len(notes) != 1 {
		t.Fatal(notes, err)
	}
	if err := os.WriteFile(notes[0], []byte("999999999"), 0o600); err != nil {
		t.Fatal(err)
	}
	wait, kill, runLimit, reapLimit = oldWait, oldKill, limit, reap
	if _, code, err := execRun(context.Background(), "sleep", "0"); err != nil || code != 0 {
		t.Error(code, err)
	}
}
