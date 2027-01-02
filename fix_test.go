package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func results(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(pluginDir, "results.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAGonePoolAndDiskKeepTheirProblem(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "scrub repaired 0B in 00:10:00 with 2 errors on Tue Jan  5 01:00:00 2027"
	s.disks["sda"] = &drive{serial: "S1", log: []string{ataEntry(2, 0x70, 100, "Completed: read failure")}}
	s.save(allOff)
	s.tick()
	if got := results(t); !strings.Contains(got, "pool:ZFS:tank") || !strings.Contains(got, "disk:S1") || strings.Contains(got, "not there now") {
		t.Fatal(got)
	}
	sent := len(s.sent)
	disk := s.disks["sda"]
	delete(s.pools, "tank")
	delete(s.disks, "sda")
	s.tick()
	s.tick()
	got := results(t)
	if !strings.Contains(got, "pool:ZFS:tank") || !strings.Contains(got, "disk:S1") || strings.Count(got, "not there now") != 2 {
		t.Errorf("gone: %s", got)
	}
	if len(s.sent) != sent {
		t.Errorf("told again: %q", s.sent[sent:])
	}
	// Back, and asleep or scrubbing: still open, and here.
	s.pools["tank"], s.disks["sda"] = "scrub in progress since Wed Jan  6 01:00:00 2027", disk
	disk.asleep = true
	s.tick()
	if got := results(t); !strings.Contains(got, "pool:ZFS:tank") || !strings.Contains(got, "disk:S1") || strings.Contains(got, "not there now") {
		t.Errorf("back: %s", got)
	}
	s.pools["tank"], disk.asleep = cleanAt, false
	disk.log = []string{ataEntry(2, 0, 200, "Completed without error")}
	s.tick()
	if got := results(t); strings.Contains(got, "tank") || strings.Contains(got, "disk:S1") {
		t.Errorf("mended: %s", got)
	}
}

func TestDataErrorsStayAfterAResilver(t *testing.T) {
	const errs = "2 data errors, use '-v' for a list"
	for _, scan := range []string{
		"resilvered 1.20G in 00:00:20 with 0 errors on Sun Jan  5 01:00:00 2025",
		"resilver in progress since Sun Jan  5 01:00:00 2025",
		"none requested",
		"scrub canceled on Sun Jan  5 01:00:00 2025",
		"scrub paused since Sun Jan  5 01:00:00 2025",
		"scrub repaired 128K in 00:10:00 with 0 errors on Sun Jan  5 01:00:00 2025",
	} {
		p := Pool{Name: "tank", Kind: "ZFS", Scan: parseZpool(zpoolText(scan, errs))}
		if level, result, _ := scrubWords(p); level != levelError || !strings.Contains(result, "could not") {
			t.Errorf("%q: %s %s", scan, level, result)
		}
		if _, result, _ := scrubWords(p); strings.Contains(result, "left") {
			t.Errorf("%q: a count the scrub did not give: %s", scan, result)
		}
		s := &State{}
		s.init()
		list := s.problems(look{pools: []Pool{p}})
		if len(list) != 1 || list[0].Title != "Pool tank: damaged data" {
			t.Errorf("%q: %+v", scan, list)
		}
	}
	p := parseZpool(zpoolText("scrub in progress since Sun Jan  5 01:00:00 2025", errs))
	if level, _, _ := scrubWords(Pool{Name: "tank", Kind: "ZFS", Scan: p}); level != levelInfo {
		t.Errorf("running: %s", level)
	}
}

func TestAPoolThatIsBackLosesTheAbsenceNoteThoughAnotherIsUnread(t *testing.T) {
	s := newServer(t)
	s.pools["tank"] = "scrub repaired 0B in 00:10:00 with 2 errors on Tue Jan  5 01:00:00 2027"
	s.save(allOff)
	s.tick()
	delete(s.pools, "tank")
	s.tick()
	if got := results(t); !strings.Contains(got, "not there now") {
		t.Fatal(got)
	}
	st := s.state()
	back := look{pools: []Pool{{Name: "tank", Kind: "ZFS", Scan: Scan{State: running}}}, poolsErr: errors.New("fast: not read")}
	if err := st.writeResults(nil, back); err != nil {
		t.Fatal(err)
	}
	if got := results(t); !strings.Contains(got, "pool:ZFS:tank") || strings.Contains(got, "not there now") {
		t.Errorf("back: %s", got)
	}
}
