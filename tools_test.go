package main

import (
	"strings"
	"testing"
	"time"
)

// The scan lines as OpenZFS 2.4 prints them (cmd/zpool/zpool_main.c,
// print_scan_scrub_resilver_status).
func zpoolText(scan, errs string) string {
	return "  pool: tank\n state: ONLINE\n  scan: " + scan + "\nconfig:\n\n\tNAME  STATE  READ WRITE CKSUM\n\ttank  ONLINE  0 0 0\n\nerrors: " + errs + "\n"
}

const noErrors = "No known data errors"

func TestZpoolScrubOutcomes(t *testing.T) {
	for _, c := range []struct{ scan, errs, state, left string }{
		{"scrub repaired 0B in 00:10:00 with 0 errors on Sun Jan  5 01:00:00 2025", noErrors, passed, ""},
		{"scrub repaired 0B in 1 days 02:03:04 with 0 errors on Sun Jan  5 01:00:00 2025", noErrors, passed, ""},
		{"scrub repaired 128K in 00:10:00 with 0 errors on Sun Jan  5 01:00:00 2025", noErrors, damaged, ""},
		{"scrub repaired 0B in 00:10:00 with 1 errors on Sun Jan  5 01:00:00 2025", "1 data errors, use '-v' for a list", damaged, ""},
		{"scrub repaired 0B in 00:10:00 with 0 errors on Sun Jan  5 01:00:00 2025", "1 data errors, use '-v' for a list", damaged, ""},
		{"scrub canceled on Sun Jan  5 01:00:00 2025", noErrors, stopped, ""},
		{"scrub in progress since Sun Jan  5 01:00:00 2025\n\t1.2T scanned, 800G issued\n\t0B repaired, 40.00% done, 01:30:00 to go", noErrors, running, "01:30:00"},
		{"scrub in progress since Sun Jan  5 01:00:00 2025\n\t0B repaired, 0.00% done, no estimated completion time", noErrors, running, ""},
		{"scrub paused since Sun Jan  5 01:00:00 2025\n\tscrub started on Sat Jan  4 01:00:00 2025", noErrors, paused, ""},
		{"resilvered 1.20G in 00:00:20 with 0 errors on Sun Jan  5 01:00:00 2025", noErrors, other, ""},
		{"resilver in progress since Sun Jan  5 01:00:00 2025", noErrors, other, ""},
		{"none requested", noErrors, never, ""},
	} {
		got := parseZpool(zpoolText(c.scan, c.errs))
		if got.State != c.state || got.Left != c.left {
			t.Errorf("%q: %s %q, want %s %q", c.scan, got.State, got.Left, c.state, c.left)
		}
	}
	got := parseZpool(zpoolText("scrub repaired 0B in 1 days 02:03:04 with 0 errors on Sun Jan  5 01:00:00 2025", noErrors))
	if got.Took != 26*time.Hour+3*time.Minute+4*time.Second || got.When.Day() != 5 {
		t.Errorf("took %v, when %v", got.Took, got.When)
	}
}

// As btrfs-progs prints them (cmds/scrub.c, _print_scrub_ss and print_scrub_summary).
func btrfsText(status, rest string) string {
	return "UUID:             c1d1e1f1-0000-4000-8000-000000000000\nScrub started:    Sun Jan  5 01:00:00 2025\nStatus:           " + status +
		"\nDuration:         0:01:05\nTotal to scrub:   1.00GiB\nRate:             100.00MiB/s\nError summary:    " + rest + "\n"
}

// The end is the start and the duration; a resumed scrub's duration holds the earlier part.
func TestBtrfsEnd(t *testing.T) {
	text := btrfsText("finished", "no errors found")
	if got := parseBtrfs(text).When.Format("15:04:05"); got != "01:01:05" {
		t.Error("finished at", got)
	}
	resumed := strings.Replace(text, "Scrub started:", "Scrub resumed:", 1)
	if got := parseBtrfs(resumed).When.Format("15:04:05"); got != "01:00:00" {
		t.Error("resumed, shown as", got)
	}
	if got := parseBtrfs(btrfsText("running", "no errors found")).When.Format("15:04:05"); got != "01:00:00" {
		t.Error("running since", got)
	}
}

// As btrfs-progs 6.14 printed it 3 seconds after "scrub start" on a released MOS (run122),
// on a file system that had been scrubbed before.
const btrfsJustStarted = `UUID:             b40abfe0-8d76-4069-a033-dd84d3c63cb5
	no stats available
Time left:        0:00:00
ETA:              Tue Dec 29 18:59:11 2026
Total to scrub:   400.70MiB
Bytes scrubbed:   0.00B  (0.00%)
Rate:             0.00B/s (some device limits set)
Error summary:    no errors found
`

// Nothing is started beside a scrub that has not written its status yet.
func TestBtrfsJustStarted(t *testing.T) {
	scan := parseBtrfs(btrfsJustStarted)
	if scan.State != running || scan.Left != "" {
		t.Errorf("%+v", scan)
	}
	what, err := busy(look{pools: []Pool{{Name: "hfbt", Kind: "Btrfs", Scan: scan}}})
	if err != nil || !strings.Contains(what, "A scrub runs") {
		t.Errorf("busy: %q %v", what, err)
	}
}

func TestBtrfsScrubOutcomes(t *testing.T) {
	for _, c := range []struct {
		text, state     string
		lost, corrected int64
	}{
		{btrfsText("finished", "no errors found"), passed, 0, 0},
		{btrfsText("finished", "csum=2\n  Corrected:      2\n  Uncorrectable:  0\n  Unverified:     0"), damaged, 0, 2},
		{btrfsText("finished", "csum=1\n  Corrected:      0\n  Uncorrectable:  1\n  Unverified:     0"), damaged, 1, 0},
		{btrfsText("aborted", "no errors found"), stopped, 0, 0},
		{btrfsText("interrupted", "no errors found"), stopped, 0, 0},
		{btrfsText("running", "no errors found"), running, 0, 0},
		{"UUID:             c1d1e1f1-0000-4000-8000-000000000000\n\tno stats available\nTotal to scrub:   400.70MiB\nRate:             0.00B/s\nError summary:    no errors found\n", never, 0, 0},
		{btrfsText("something new", "no errors found"), other, 0, 0},
	} {
		got := parseBtrfs(c.text)
		if got.State != c.state || got.Errors != c.lost || got.Repaired != c.corrected {
			t.Errorf("%q: %+v, want %s %d %d", c.text, got, c.state, c.lost, c.corrected)
		}
	}
}

// As smartctl -j prints it (ataprint.cpp, nvmeprint.cpp, scsiprint.cpp).
func ataJSON(current int, table string) string {
	return `{"device":{"protocol":"ATA"},"smart_support":{"available":true},"power_on_time":{"hours":1000},
	"ata_smart_data":{"self_test":{"status":{"value":` + itoa(current) + `,"remaining_percent":90},"polling_minutes":{"short":2,"extended":420}},"capabilities":{"self_tests_supported":true}},
	"ata_smart_self_test_log":{"standard":{"table":[` + table + `]}}}`
}

func ataEntry(kind, status, hours int, text string) string {
	return `{"type":{"value":` + itoa(kind) + `},"status":{"value":` + itoa(status) + `,"string":"` + text + `"},"lifetime_hours":` + itoa(hours) + `}`
}

const (
	standbyJSON = `{"smartctl":{"messages":[{"string":"Device is in STANDBY mode, exit(2)","severity":"information"}]}}`
	bridgeJSON  = `{"smartctl":{"messages":[{"string":"/dev/sdc: Unknown USB bridge [0x1234:0x5678]","severity":"error"}]}}`
)

func smartOf(text string, code int) Disk {
	var d Disk
	parseSmart(&d, []byte(text), code)
	return d
}

func TestSelfTestOutcomes(t *testing.T) {
	d := smartOf(ataJSON(0, ataEntry(1, 0, 999, "Completed without error")+","+ataEntry(2, 0x70, 900, "Completed: read failure")+","+ataEntry(2, 0x10, 800, "Aborted by host")), 0)
	if d.Cannot != "" || d.Running || d.ShortFor != 2*time.Minute || d.LongFor != 7*time.Hour || len(d.Log) != 3 ||
		d.Log[0].State != passed || d.Log[1].State != damaged || d.Log[2].State != stopped || d.Log[1].Kind != "long" {
		t.Errorf("ATA: %+v", d)
	}
	if d := smartOf(ataJSON(0xf9, ""), 0); !d.Running || d.Percent != 10 {
		t.Errorf("ATA running: %+v", d)
	}
	nvme := `{"device":{"protocol":"NVMe"},"nvme_optional_admin_commands":{"self_test":true},"nvme_self_test_log":{"current_self_test_operation":{"value":0},
	"table":[{"self_test_code":{"value":2},"self_test_result":{"value":2,"string":"Aborted: Controller Reset"},"power_on_hours":50},
	{"self_test_code":{"value":1},"self_test_result":{"value":7,"string":"Completed: failed segments"},"power_on_hours":40}]}}`
	if d := smartOf(nvme, 0); len(d.Log) != 2 || d.Log[0].State != stopped || d.Log[1].State != damaged || d.LongFor != 0 {
		t.Errorf("NVMe: %+v", d)
	}
	if d := smartOf(`{"device":{"protocol":"NVMe"},"nvme_optional_admin_commands":{"self_test":false}}`, 0); d.Cannot != "This drive has no self-test." {
		t.Errorf("NVMe without: %+v", d)
	}
	sas := `{"device":{"protocol":"SCSI"},"smart_support":{"available":true},"scsi_self_test_0":{"code":{"value":2},"result":{"value":0,"string":"Completed"},"power_on_time":{"hours":70}},
	"scsi_self_test_1":{"code":{"value":1},"result":{"value":1,"string":"Aborted (by user command)"},"power_on_time":{"hours":60}},"scsi_extended_self_test_seconds":3600}`
	if d := smartOf(sas, 0); len(d.Log) != 2 || d.Log[0].State != passed || d.Log[1].State != stopped || d.LongFor != time.Hour {
		t.Errorf("SAS: %+v", d)
	}
	if d := smartOf(standbyJSON, 2); !d.Asleep || d.Cannot != "" {
		t.Errorf("asleep: %+v", d)
	}
	if d := smartOf(bridgeJSON, 1); d.Asleep || d.Cannot == "" {
		t.Errorf("USB bridge: %+v", d)
	}
}

// A test that was stopped is never a success, and a fault stays until a test
// that covers it passes.
func TestSelfTestJudgement(t *testing.T) {
	e := func(kind, state string) Test { return Test{Kind: kind, State: state, Text: "x", Hours: 1} }
	for _, c := range []struct {
		log   []Test
		level string
	}{
		{nil, levelInfo},
		{[]Test{e("short", passed)}, levelOK},
		{[]Test{e("long", stopped), e("short", passed)}, levelWarning},
		{[]Test{e("short", passed), e("long", damaged)}, levelError},
		{[]Test{e("long", passed), e("long", damaged)}, levelOK},
		{[]Test{e("long", passed), e("short", damaged)}, levelOK},
		{[]Test{e("short", passed), e("short", damaged)}, levelOK},
		{[]Test{e("short", stopped), e("short", damaged)}, levelError},
		{[]Test{e("short", other)}, levelWarning},
	} {
		if level, result, _ := testWords(c.log); level != c.level {
			t.Errorf("%v: %s %q, want %s", c.log, level, result, c.level)
		}
	}
}
