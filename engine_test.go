package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func itoa(i int) string { return strconv.Itoa(i) }

// server is a made-up machine behind the tools.
type server struct {
	t     *testing.T
	clock time.Time
	pools map[string]string // ZFS pool: scan line
	btrfs string            // the text of btrfs scrub status, "" no Btrfs
	disks map[string]*drive
	calls []string
	sent  []string
}

type drive struct {
	serial  string
	asleep  bool
	running bool
	log     []string // ataEntry, newest first
}

func newServer(t *testing.T) *server {
	s := &server{t: t, clock: time.Date(2027, 1, 4, 2, 0, 0, 0, time.Local), pools: map[string]string{}, disks: map[string]*drive{}}
	dir := t.TempDir()
	for p, name := range map[*string]string{&pluginDir: "plugin", &runDir: "run", &procDir: "proc", &snapraid: "snapraid"} {
		old, path := *p, filepath.Join(dir, name)
		*p = path
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { *p = old })
	}
	cronFile, mountsFile, powerFile = filepath.Join(dir, "cron.json"), filepath.Join(dir, "mounts"), filepath.Join(dir, "power.json")
	ownLog = filepath.Join(dir, "log")
	s.write(mountsFile, "")
	oldRun, oldNotify, oldNow := run, notify, now
	t.Cleanup(func() { run, notify, now = oldRun, oldNotify, oldNow })
	now = func() time.Time { return s.clock }
	notify = func(head, message, priority string) error {
		s.sent = append(s.sent, priority+" | "+head+" | "+message)
		return nil
	}
	run = s.run
	return s
}

func (s *server) write(path, text string) {
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

func (s *server) run(_ context.Context, name string, args ...string) ([]byte, int, error) {
	line := name + " " + strings.Join(args, " ")
	s.calls = append(s.calls, line)
	last := []string{""}
	if len(args) > 0 {
		last = args[len(args)-1:]
	}
	switch {
	case name == cronUpdate:
		return nil, 0, nil
	case line == "zpool list -H -o name":
		var names []string
		for n := range s.pools {
			names = append(names, n)
		}
		slices.Sort(names)
		return []byte(strings.Join(names, "\n")), 0, nil
	case strings.HasPrefix(line, "zpool status "):
		return []byte(zpoolText(s.pools[last[0]], noErrors)), 0, nil
	case strings.HasPrefix(line, "zpool scrub "):
		s.pools[last[0]] = "scrub in progress since Mon Jan  4 02:00:00 2027"
		return nil, 0, nil
	case strings.HasPrefix(line, "btrfs scrub status "):
		return []byte(s.btrfs), 0, nil
	case name == "btrfs":
		return nil, 0, nil
	case name == "lsblk":
		type d struct {
			Name   string `json:"name"`
			Type   string `json:"type"`
			Serial string `json:"serial"`
			Model  string `json:"model"`
		}
		var list []d
		for dev, x := range s.disks {
			list = append(list, d{dev, "disk", x.serial, "Model"})
		}
		slices.SortFunc(list, func(a, b d) int { return strings.Compare(a.Name, b.Name) })
		b, err := json.Marshal(map[string]any{"blockdevices": list})
		return b, 0, err
	case name == "smartctl":
		x := s.disks[strings.TrimPrefix(last[0], "/dev/")]
		if x.asleep && slices.Contains(args, "standby") {
			return []byte(standbyJSON), 2, nil
		}
		if slices.Contains(args, "-t") {
			x.running, x.asleep = true, false
			return []byte(`{}`), 0, nil
		}
		current := 0
		if x.running {
			current = 0xf9
		}
		return []byte(ataJSON(current, strings.Join(x.log, ","))), 0, nil
	}
	return nil, -1, errors.New("not made up: " + line)
}

func (s *server) save(set string) { s.write(filepath.Join(pluginDir, "settings.json"), set) }

func (s *server) tick() {
	s.t.Helper()
	if err := tick(context.Background()); err != nil {
		s.t.Fatal(err)
	}
}

// started are the scrubs and self-tests the program asked for.
func (s *server) started() (list []string) {
	for _, c := range s.calls {
		if strings.HasPrefix(c, "zpool scrub ") || strings.Contains(c, " -t ") {
			list = append(list, c)
		}
	}
	return list
}

func (s *server) state() *State {
	s.t.Helper()
	st, err := readState()
	if err != nil {
		s.t.Fatal(err)
	}
	return st
}

const (
	scrubs  = `{"scrub":1,"short":0,"long":0,"start":"02:00","leave_asleep":true}`
	shorts  = `{"scrub":0,"short":1,"long":0,"start":"02:00","leave_asleep":true}`
	waking  = `{"scrub":0,"short":1,"long":0,"start":"02:00","leave_asleep":false}`
	longs   = `{"scrub":0,"short":0,"long":1,"start":"02:00","leave_asleep":true}`
	allOff  = `{"scrub":0,"short":0,"long":0,"start":"02:00","leave_asleep":true}`
	cleanAt = "scrub repaired 0B in 03:00:00 with 0 errors on Mon Jan  4 05:00:00 2027"
)

func TestNothingRunsAtInstall(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	if err := dispatch(context.Background(), io.Discard, []string{"schedule"}); err != nil {
		t.Fatal(err)
	}
	s.tick()
	if len(s.calls) != 0 {
		t.Errorf("before the page was saved: %q", s.calls)
	}
	if _, err := os.Stat(cronFile); err == nil {
		t.Error("a cron entry without settings")
	}
	s.save(allOff)
	s.tick()
	if got := s.started(); len(got) != 0 {
		t.Errorf("everything off, yet %q", got)
	}
}

func TestOneJobAtATime(t *testing.T) {
	s := newServer(t)
	s.pools["alpha"], s.pools["beta"] = "none requested", "none requested"
	s.save(scrubs)
	s.tick()
	s.clock = s.clock.Add(15 * time.Minute)
	s.tick()
	if got := s.started(); !slices.Equal(got, []string{"zpool scrub alpha"}) {
		t.Fatalf("started %q", got)
	}
	s.pools["alpha"] = cleanAt
	s.clock = s.clock.Add(time.Hour)
	s.tick()
	if got := s.started(); !slices.Equal(got, []string{"zpool scrub alpha", "zpool scrub beta"}) {
		t.Errorf("after the first ended: %q", got)
	}
	if len(s.sent) != 0 {
		t.Errorf("a clean scrub told %q", s.sent)
	}
}

func TestOutsideTheWindow(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	s.save(scrubs)
	s.clock = s.clock.Add(9 * time.Hour)
	s.tick()
	if got := s.started(); len(got) != 0 {
		t.Errorf("at 11:00: %q", got)
	}
}

// The state is on the flash drive; after a restart the tool says what runs.
func TestRestartInTheMiddle(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	s.disks["sda"] = &drive{serial: "S1"}
	s.save(`{"scrub":1,"short":1,"long":0,"start":"02:00","leave_asleep":true}`)
	s.tick()
	if err := os.RemoveAll(runDir); err != nil {
		t.Fatal(err)
	}
	s.clock = s.clock.Add(30 * time.Minute)
	s.tick()
	if got := s.started(); !slices.Equal(got, []string{"zpool scrub tank"}) || s.state().Job == nil {
		t.Errorf("after a restart: %q, job %+v", got, s.state().Job)
	}
}

// A self-test the restart broke off is told as stopped, not as passed.
func TestSelfTestBrokenOffByRestart(t *testing.T) {
	s := newServer(t)
	s.disks["sda"] = &drive{serial: "S1", log: []string{ataEntry(1, 0, 100, "Completed without error")}}
	s.save(shorts)
	s.tick()
	s.disks["sda"].running = false
	s.disks["sda"].log = append([]string{ataEntry(1, 0x20, 1000, "Interrupted (host reset)")}, s.disks["sda"].log...)
	s.clock = s.clock.Add(30 * time.Minute)
	s.tick()
	if s.state().Job != nil || len(s.sent) != 1 || !strings.Contains(s.sent[0], "stopped before the end") {
		t.Errorf("job %+v, sent %q", s.state().Job, s.sent)
	}
}

// An old passed entry in the log is not the result of the test just asked for.
func TestNoResultIsNotSuccess(t *testing.T) {
	s := newServer(t)
	s.disks["sda"] = &drive{serial: "S1", log: []string{ataEntry(1, 0, 100, "Completed without error")}}
	s.save(shorts)
	s.tick()
	s.disks["sda"].running = false
	s.clock = s.clock.Add(30 * time.Minute)
	s.tick()
	if len(s.sent) != 1 || !strings.Contains(s.sent[0], "recorded no result") {
		t.Errorf("sent %q", s.sent)
	}
}

func TestPoolGoneAndDiskGone(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	s.save(scrubs)
	s.tick()
	delete(s.pools, "tank")
	s.clock = s.clock.Add(time.Hour)
	s.tick()
	s.tick()
	if s.state().Job != nil || len(s.sent) != 1 || !strings.Contains(s.sent[0], "gone before") {
		t.Errorf("pool: job %+v, sent %q", s.state().Job, s.sent)
	}
	s = newServer(t)
	s.disks["sda"] = &drive{serial: "S1"}
	s.save(shorts)
	s.tick()
	delete(s.disks, "sda")
	s.clock = s.clock.Add(time.Hour)
	s.tick()
	if s.state().Job != nil || len(s.sent) != 1 || !strings.Contains(s.sent[0], "gone before") {
		t.Errorf("disk: job %+v, sent %q", s.state().Job, s.sent)
	}
}

func TestStoppedScrubToldOnceThenWellAgain(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "scrub canceled on Mon Jan  4 01:00:00 2027"
	s.save(allOff)
	s.tick()
	s.tick()
	if len(s.sent) != 1 || !strings.Contains(s.sent[0], "stopped before the end") || strings.Contains(s.sent[0], "no errors") {
		t.Fatalf("sent %q", s.sent)
	}
	b, err := os.ReadFile(filepath.Join(pluginDir, "results.json"))
	if err != nil || !strings.Contains(string(b), `"pool:ZFS:tank"`) {
		t.Errorf("results file: %s %v", b, err)
	}
	s.pools["tank"] = "scrub repaired 0B in 00:10:00 with 2 errors on Tue Jan  5 01:00:00 2027"
	s.tick()
	s.tick()
	if len(s.sent) != 2 || !strings.HasPrefix(s.sent[1], "alert |") {
		t.Fatalf("a changed problem: %q", s.sent)
	}
	s.pools["tank"] = "scrub repaired 0B in 00:10:00 with 2 errors on Sat Jan  9 01:00:00 2027"
	s.tick()
	if len(s.sent) != 2 {
		t.Fatalf("the same finding on a later date is told again: %q", s.sent)
	}
	s.pools["tank"] = "scrub in progress since Wed Jan  6 01:00:00 2027"
	s.tick()
	if len(s.sent) != 2 {
		t.Fatalf("a running scrub is not well again: %q", s.sent)
	}
	s.pools["tank"] = cleanAt
	s.tick()
	s.tick()
	if len(s.sent) != 3 || !strings.Contains(s.sent[2], "well again") {
		t.Errorf("well again: %q", s.sent)
	}
	if b, err = os.ReadFile(filepath.Join(pluginDir, "results.json")); err != nil || strings.Contains(string(b), "tank") {
		t.Errorf("results file after: %s %v", b, err)
	}
}

func TestClockJumps(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	s.save(scrubs)
	s.tick()
	s.pools["tank"] = cleanAt
	// Set back two years: the last start now lies in the future.
	s.clock = s.clock.AddDate(-2, 0, 0)
	s.tick()
	s.clock = s.clock.AddDate(0, 1, 0)
	s.tick()
	if got := s.started(); len(got) != 2 {
		t.Fatalf("a month after the clock was set back: %q", got)
	}
	s.pools["tank"] = cleanAt
	// Set forward years: once, not once for each month.
	s.clock = s.clock.AddDate(5, 0, 0)
	s.tick()
	s.pools["tank"] = cleanAt
	s.tick()
	if got := s.started(); len(got) != 3 {
		t.Errorf("after a jump forward: %q", got)
	}
}

func TestMissedNight(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	s.save(scrubs)
	s.tick()
	s.pools["tank"] = cleanAt
	s.tick()
	// Off for ten weeks, on again at noon.
	s.clock = s.clock.AddDate(0, 0, 70).Add(10 * time.Hour)
	s.tick()
	if len(s.started()) != 1 {
		t.Fatalf("outside the window: %q", s.started())
	}
	if len(s.sent) != 1 || !strings.Contains(s.sent[0], "scrub of tank") || !strings.Contains(s.sent[0], "02:00") {
		t.Fatalf("missed: %q", s.sent)
	}
	s.clock = s.clock.Add(14 * time.Hour)
	s.tick()
	s.pools["tank"] = cleanAt
	s.clock = s.clock.Add(15 * time.Minute)
	s.tick()
	if len(s.started()) != 2 || s.state().Note["missed"] != "" || len(s.sent) != 1 {
		t.Errorf("next night: %q, notes %v, sent %q", s.started(), s.state().Note, s.sent)
	}
}

func TestSleepingDisk(t *testing.T) {
	s := newServer(t)
	s.disks["sda"] = &drive{serial: "S1", asleep: true}
	s.save(shorts)
	s.tick()
	if got := s.started(); len(got) != 0 || !s.disks["sda"].asleep || len(s.sent) != 0 {
		t.Fatalf("asleep: started %q, sent %q", got, s.sent)
	}
	for _, c := range s.calls {
		if strings.HasPrefix(c, "smartctl") && !strings.Contains(c, "-n standby") {
			t.Errorf("may wake the disk: %s", c)
		}
	}
	if err := startNow(context.Background(), "test-short", "S1"); err == nil || !strings.Contains(err.Error(), "asleep") {
		t.Errorf("button on a sleeping disk: %v", err)
	}
	s.save(waking)
	s.tick()
	if got := s.started(); !slices.Equal(got, []string{"smartctl -j -t short /dev/sda"}) {
		t.Errorf("waking turned on: %q", got)
	}
}

// A disk that was woken told no hours before the start: its old log entry is
// not the result of this test.
func TestWokenDiskOldResult(t *testing.T) {
	s := newServer(t)
	s.disks["sda"] = &drive{serial: "S1", asleep: true, log: []string{ataEntry(1, 0, 100, "Completed without error")}}
	s.save(waking)
	s.tick()
	s.disks["sda"].running = false
	s.clock = s.clock.Add(30 * time.Minute)
	s.tick()
	if len(s.sent) != 1 || !strings.Contains(s.sent[0], "recorded no result") {
		t.Errorf("sent %q", s.sent)
	}
}

func TestAwakeDiskStartKeepsStandbyGuard(t *testing.T) {
	s := newServer(t)
	s.disks["sda"] = &drive{serial: "S1"}
	s.save(shorts)
	s.tick()
	if got := s.started(); !slices.Equal(got, []string{"smartctl -n standby -j -t short /dev/sda"}) {
		t.Errorf("%q", got)
	}
}

func TestOtherWorkHolds(t *testing.T) {
	for name, set := range map[string]func(*server){
		"parity": func(s *server) {
			s.write(filepath.Join(procDir, "nmdstat"), "mdResyncAction=check P\nmdResyncPos=100\n")
		},
		"md": func(s *server) { s.write(filepath.Join(procDir, "mdstat"), "[=>..] check = 5.0%\n") },
		"snapraid": func(s *server) {
			s.write(filepath.Join(snapraid, "a.socket"), "")
		},
		"another self-test": func(s *server) { s.disks["sdb"] = &drive{serial: "S2", running: true} },
		"btrfs scrub": func(s *server) {
			s.write(mountsFile, "/dev/sdz /mnt/cache btrfs rw 0 0\n")
			s.btrfs = btrfsText("running", "no errors found")
		},
		"resilver": func(s *server) { s.pools["other"] = "resilver in progress since Mon Jan  4 01:00:00 2027" },
	} {
		s := newServer(t)
		s.pools["tank"] = "none requested"
		set(s)
		s.save(scrubs)
		s.tick()
		if got := s.started(); len(got) != 0 {
			t.Errorf("%s: %q", name, got)
		}
		if err := startNow(context.Background(), "scrub", "tank"); err == nil {
			t.Errorf("%s: the button started a scrub", name)
		}
	}
}

func TestSwitchOffBeforeTheEnd(t *testing.T) {
	s := newServer(t)
	s.disks["sda"] = &drive{serial: "S1"} // a long test takes it 7 hours
	s.write(powerFile, `{"enabled":true,"days":{"mon":{"off":"06:00"},"tue":{"off":""}}}`)
	s.save(longs)
	s.tick()
	if got := s.started(); len(got) != 0 || len(s.sent) != 1 || !strings.Contains(s.sent[0], "switches off at 06:00") {
		t.Fatalf("started %q, sent %q", got, s.sent)
	}
	s.clock = s.clock.AddDate(0, 0, 1)
	s.tick()
	if len(s.started()) != 1 {
		t.Errorf("a night without a switch-off: %q", s.started())
	}
}

func TestSecondRunHoldsBack(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	s.save(scrubs)
	release, ok, err := lock(0)
	if err != nil || !ok {
		t.Fatal(err)
	}
	defer release()
	s.tick()
	if len(s.started()) != 0 {
		t.Errorf("with the lock held: %q", s.started())
	}
}

func TestNamesAreChecked(t *testing.T) {
	s := newServer(t)
	s.pools["-a"] = "none requested"
	s.disks["sda"] = &drive{serial: "S1"}
	s.save(scrubs)
	s.tick()
	if len(s.started()) != 0 {
		t.Errorf("a name that reads as an option: %q", s.started())
	}
	for _, c := range [][2]string{{"scrub", "-a"}, {"scrub", "nope"}, {"test-short", "/dev/sda"}, {"test-short", "-x"}} {
		if err := startNow(context.Background(), c[0], c[1]); err == nil {
			t.Errorf("%v was accepted", c)
		}
	}
	if err := startTest(context.Background(), "sda;reboot", "short", true); err == nil {
		t.Error("a device name with more in it was accepted")
	}
}

func TestCronKeepsOthers(t *testing.T) {
	s := newServer(t)
	s.write(cronFile, `[{"id":"other","command":"x"}]`)
	s.save(allOff)
	for _, args := range [][]string{{"schedule"}, {"schedule"}} {
		if err := dispatch(context.Background(), io.Discard, args); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(cronFile)
	if err != nil || strings.Count(string(b), `"id"`) != 2 || !strings.Contains(string(b), command+" tick") {
		t.Fatalf("%s %v", b, err)
	}
	if err := dispatch(context.Background(), io.Discard, []string{"remove"}); err != nil {
		t.Fatal(err)
	}
	if b, err = os.ReadFile(cronFile); err != nil || strings.Contains(string(b), command) || !strings.Contains(string(b), "other") {
		t.Errorf("%s %v", b, err)
	}
}

// The status call changes nothing on the server.
func TestStatusOnlyReads(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "none requested"
	s.disks["sda"] = &drive{serial: "S1", asleep: true}
	a := status(context.Background())
	if len(a.Pools) != 1 || !a.Pools[0].CanStart || len(a.Disks) != 1 || !strings.Contains(a.Disks[0].Result, "Asleep") {
		t.Errorf("%+v", a)
	}
	if len(s.started()) != 0 || !s.disks["sda"].asleep {
		t.Error("status started or woke something")
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "state.json")); err == nil {
		t.Error("status wrote the state")
	}
}

// The files that must spell the name agree with name.sh.
func TestNameAgrees(t *testing.T) {
	for _, f := range []string{"functions", filepath.Join("plugins", slug+".json"), "README.md"} {
		b, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(b), command) && !strings.Contains(string(b), title) {
			t.Errorf("%s does not name %s: %v", f, command, err)
		}
	}
	if slug == "" || title == "" {
		t.Error("name.sh is not read")
	}
}

func TestUnreadPoolKeepsItsProblem(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "scrub repaired 0B in 00:10:00 with 2 errors on Tue Jan  5 01:00:00 2027"
	s.save(allOff)
	s.tick()
	run = func(ctx context.Context, name string, args ...string) ([]byte, int, error) {
		if name == "zpool" {
			return nil, 1, nil
		}
		return s.run(ctx, name, args...)
	}
	if err := tick(context.Background()); err != nil {
		t.Log(err)
	}
	b, err := os.ReadFile(filepath.Join(pluginDir, "results.json"))
	if err != nil || !strings.Contains(string(b), `"pool:ZFS:tank"`) {
		t.Errorf("the problem of the pool that was not read is gone: %s %v", b, err)
	}
	if len(s.sent) != 1 {
		t.Errorf("sent %q", s.sent)
	}
}
