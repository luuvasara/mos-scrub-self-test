// What zpool, btrfs and smartctl say, read from their own text.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Outcomes of a scrub or a self-test. Only passed is a success.
const (
	never   = "never"   // none recorded
	running = "running" // under way
	paused  = "paused"
	passed  = "passed"
	damaged = "damaged" // ran to the end and found trouble
	stopped = "stopped" // ended before the end: nothing is known about the rest
	other   = "other"   // a resilver, or words this program does not know
)

// Scan is a pool's last or current scrub.
type Scan struct {
	State      string
	When       time.Time // the end, or the start while running
	Took       time.Duration
	Errors     int64  // blocks that could not be repaired
	Repaired   int64  // errors found and repaired (Btrfs), or 1 if ZFS repaired anything
	RepairedAs string // the tool's own words, ex. "128K"
	Left       string // time left, as the tool says it; empty: no estimate
	DataErrors bool   // ZFS names data errors, and the scan line holds no result that says so
}

var (
	zfsDone     = regexp.MustCompile(`scrub repaired (\S+) in (?:(\d+) days )?(\d+):(\d\d):(\d\d) with (\d+) errors on (.+)`)
	zfsCanceled = regexp.MustCompile(`scrub canceled on (.+)`)
	zfsRunning  = regexp.MustCompile(`scrub in progress since (.+)`)
	zfsPaused   = regexp.MustCompile(`scrub paused since (.+)`)
	zfsLeft     = regexp.MustCompile(`, ((?:\d+ days )?\d+:\d\d:\d\d) to go`)
	zfsBad      = regexp.MustCompile(`(?m)^errors: (.+)$`)
)

func ctime(s string) time.Time {
	t, err := time.ParseInLocation(time.ANSIC, strings.TrimSpace(s), time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

// parseZpool reads the text of "zpool status POOL".
func parseZpool(text string) Scan {
	var s Scan
	switch {
	case strings.Contains(text, "resilver in progress"):
		s = Scan{State: other}
	case zfsRunning.MatchString(text):
		s = Scan{State: running, When: ctime(zfsRunning.FindStringSubmatch(text)[1])}
		if m := zfsLeft.FindStringSubmatch(text); m != nil {
			s.Left = m[1]
		}
	case zfsPaused.MatchString(text):
		s = Scan{State: paused, When: ctime(zfsPaused.FindStringSubmatch(text)[1])}
	case zfsCanceled.MatchString(text):
		s = Scan{State: stopped, When: ctime(zfsCanceled.FindStringSubmatch(text)[1])}
	case zfsDone.MatchString(text):
		m := zfsDone.FindStringSubmatch(text)
		n := func(i int) time.Duration { v, _ := strconv.Atoi(m[i]); return time.Duration(v) }
		s = Scan{State: passed, When: ctime(m[7]), RepairedAs: m[1],
			Took: n(2)*24*time.Hour + n(3)*time.Hour + n(4)*time.Minute + n(5)*time.Second}
		s.Errors, _ = strconv.ParseInt(m[6], 10, 64)
		if m[1] != "0B" {
			s.Repaired = 1
		}
		if s.Errors > 0 || s.Repaired > 0 {
			s.State = damaged
		}
	case strings.Contains(text, "scan: none requested") || !strings.Contains(text, "scan:"):
		s = Scan{State: never}
	default:
		s = Scan{State: other}
	}
	// Data errors the pool still holds are trouble whatever the scan line says.
	if m := zfsBad.FindStringSubmatch(text); m != nil && m[1] != "No known data errors" && s.State != running {
		if s.State == passed {
			s.State = damaged
		}
		// Else the state stays: it also tells whether a scrub or resilver runs. The scrub's own count is
		// shown when it has one; none is made up for it.
		s.DataErrors = s.Errors == 0
	}
	return s
}

var (
	btrfsStatus  = regexp.MustCompile(`(?m)^Status:\s+(\S+)`)
	btrfsStarted = regexp.MustCompile(`(?m)^Scrub (?:started|resumed):\s+(.+)$`)
	btrfsTook    = regexp.MustCompile(`(?m)^Duration:\s+(\d+):(\d\d):(\d\d)`)
	btrfsLeft    = regexp.MustCompile(`(?m)^Time left:\s+(\d+:\d\d:\d\d)`)
	btrfsSummary = regexp.MustCompile(`(?m)^Error summary:\s+(.+)$`)
	btrfsFixed   = regexp.MustCompile(`(?m)^\s+Corrected:\s+(\d+)`)
	btrfsLost    = regexp.MustCompile(`(?m)^\s+Uncorrectable:\s+(\d+)`)
)

// parseBtrfs reads the text of "btrfs scrub status MOUNT".
func parseBtrfs(text string) Scan {
	m := btrfsStatus.FindStringSubmatch(text)
	if m == nil {
		// For its first seconds a scrub has written no status. The time left is
		// printed only while the kernel says that one runs (cmds/scrub.c).
		if btrfsLeft.MatchString(text) {
			return Scan{State: running}
		}
		if strings.Contains(text, "no stats available") {
			return Scan{State: never}
		}
		return Scan{State: other}
	}
	var s Scan
	if t := btrfsStarted.FindStringSubmatch(text); t != nil {
		s.When = ctime(t[1])
	}
	if t := btrfsTook.FindStringSubmatch(text); t != nil {
		d, err := time.ParseDuration(t[1] + "h" + t[2] + "m" + t[3] + "s")
		if err == nil {
			s.Took = d
		}
	}
	// When is the end, unless it still runs. A resumed scrub's time holds the part
	// before the break too, so there the time it was resumed stands.
	if m[1] != "running" && !s.When.IsZero() && !strings.Contains(text, "Scrub resumed:") {
		s.When = s.When.Add(s.Took)
	}
	number := func(re *regexp.Regexp) int64 {
		n := re.FindStringSubmatch(text)
		if n == nil {
			return 0
		}
		v, _ := strconv.ParseInt(n[1], 10, 64)
		return v
	}
	s.Errors, s.Repaired = number(btrfsLost), number(btrfsFixed)
	sum := btrfsSummary.FindStringSubmatch(text)
	found := sum != nil && strings.TrimSpace(sum[1]) != "no errors found"
	switch m[1] {
	case "running":
		s.State = running
		if l := btrfsLeft.FindStringSubmatch(text); l != nil {
			s.Left = l[1]
		}
	case "finished":
		switch {
		case sum == nil:
			s.State = other
		case found:
			s.State, s.RepairedAs = damaged, strings.TrimSpace(sum[1])
		default:
			s.State = passed
		}
	case "aborted", "interrupted":
		s.State = stopped
		if found {
			s.RepairedAs = strings.TrimSpace(sum[1])
		}
	default:
		s.State = other
	}
	return s
}

// ---- pools

// Pool is a ZFS or Btrfs pool and its scrub.
type Pool struct {
	Name, Kind, At string // At: what the tool is given
	Scan           Scan
	Balance        bool // a Btrfs balance or replace runs
	resilver       bool
}

// A ZFS pool name begins with a letter, so it cannot be taken for an option.
var poolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]*$`)

var octal = regexp.MustCompile(`\\[0-7]{3}`)

// pools reads every ZFS pool and every mounted Btrfs file system below /mnt.
// err tells that the list may be short: a pool not in it is then not known gone.
func pools(ctx context.Context) ([]Pool, error) {
	var list []Pool
	var errs []error
	out, code, err := run(ctx, "zpool", "list", "-H", "-o", "name")
	switch {
	case missing(err):
	case err != nil || code != 0:
		errs = append(errs, errors.Join(fmt.Errorf("zpool list failed (status %d)", code), err))
	default:
		for _, name := range strings.Split(string(out), "\n") {
			if !poolName.MatchString(name) {
				continue
			}
			p := Pool{Name: name, Kind: "ZFS", At: name, Scan: Scan{State: other}}
			text, code, err := run(ctx, "zpool", "status", name)
			if err != nil || code != 0 {
				errs = append(errs, errors.Join(fmt.Errorf("zpool status %s failed (status %d)", name, code), err))
			} else {
				p.Scan = parseZpool(string(text))
				p.resilver = strings.Contains(string(text), "resilver in progress")
			}
			list = append(list, p)
		}
	}
	b, err := os.ReadFile(mountsFile)
	if err != nil {
		return list, errors.Join(append(errs, err)...)
	}
	var mounts []string
	devices := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[2] != "btrfs" || devices[f[0]] {
			continue
		}
		at := octal.ReplaceAllStringFunc(f[1], func(o string) string {
			n, _ := strconv.ParseUint(o[1:], 8, 8)
			return string([]byte{byte(n)})
		})
		if strings.HasPrefix(at, "/mnt/") {
			devices[f[0]] = true
			mounts = append(mounts, at)
		}
	}
	for _, at := range mounts {
		p := Pool{Name: filepath.Base(at), Kind: "Btrfs", At: at, Scan: Scan{State: other}}
		text, code, err := run(ctx, "btrfs", "scrub", "status", at)
		if err != nil || code != 0 {
			errs = append(errs, errors.Join(fmt.Errorf("btrfs scrub status %s failed (status %d)", at, code), err))
		} else {
			p.Scan = parseBtrfs(string(text))
		}
		// "balance status" ends with 1 while a balance runs, so its words decide.
		balance, _, err := run(ctx, "btrfs", "balance", "status", at)
		if err != nil {
			errs = append(errs, err)
		}
		replace, _, err := run(ctx, "btrfs", "replace", "status", "-1", at)
		if err != nil {
			errs = append(errs, err)
		}
		p.Balance = strings.Contains(string(balance), "is running") ||
			(strings.Contains(string(replace), "% done") && !strings.Contains(string(replace), "finished") && !strings.Contains(string(replace), "canceled"))
		list = append(list, p)
	}
	return list, errors.Join(errs...)
}

var mdWork = regexp.MustCompile(`\b(resync|recovery|reshape|check) *=`)

// otherWork names what else reads the disks now.
func otherWork() (string, error) {
	optional := func(file string) (string, error) {
		b, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return string(b), err
	}
	nmd, err := optional(filepath.Join(procDir, "nmdstat"))
	if err != nil {
		return "", err
	}
	value := map[string]string{}
	for _, l := range strings.Split(nmd, "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			value[k] = strings.TrimSpace(v)
		}
	}
	busy := func(k string) bool { n, err := strconv.ParseInt(value[k], 10, 64); return err == nil && n > 0 }
	if value["mdResyncAction"] != "" && (busy("mdResyncPos") || busy("mdResyncDt") || busy("mdResyncDb")) {
		return "Parity work of the array is going on.", nil
	}
	md, err := optional(filepath.Join(procDir, "mdstat"))
	if err != nil {
		return "", err
	}
	if mdWork.MatchString(md) {
		return "A Linux RAID is being rebuilt or checked.", nil
	}
	socks, err := filepath.Glob(filepath.Join(snapraid, "*.socket"))
	if err != nil {
		return "", err
	}
	comms, err := filepath.Glob(filepath.Join(procDir, "[0-9]*", "comm"))
	if err != nil {
		return "", err
	}
	if len(socks) > 0 || slices.ContainsFunc(comms, func(f string) bool {
		b, err := os.ReadFile(f) // a process that just ended reads as nothing
		return err == nil && strings.TrimSpace(string(b)) == "snapraid"
	}) {
		return "SnapRAID is running.", nil
	}
	return "", nil
}

// ---- disks

// Test is one entry of a drive's self-test log.
type Test struct {
	Kind  string `json:"kind"` // short or long
	State string `json:"state"`
	Text  string `json:"text"`  // the drive's words
	Hours int64  `json:"hours"` // the drive's power-on hours at the end
}

// Disk is a drive and what it says about self-tests.
type Disk struct {
	Key, Dev, Model, Serial string
	Asleep                  bool
	Cannot                  string // why no self-test can be asked for; empty: it can
	Running                 bool
	Percent                 int // done, when the drive says it; else -1
	ShortFor, LongFor       time.Duration
	Hours                   int64
	Log                     []Test // newest first
}

var (
	diskName = regexp.MustCompile(`^(sd[a-z]+|hd[a-z]+|vd[a-z]+|xvd[a-z]+|nvme[0-9]+n[0-9]+)$`)
)

type smartAnswer struct {
	Smartctl struct {
		Messages []struct {
			String string `json:"string"`
		} `json:"messages"`
	} `json:"smartctl"`
	Device struct {
		Protocol string `json:"protocol"`
	} `json:"device"`
	Support *struct {
		Available bool `json:"available"`
	} `json:"smart_support"`
	PowerOn struct {
		Hours int64 `json:"hours"`
	} `json:"power_on_time"`
	ATA *struct {
		SelfTest struct {
			Status struct {
				Value     int  `json:"value"`
				Remaining *int `json:"remaining_percent"`
			} `json:"status"`
			Polling struct {
				Short    int `json:"short"`
				Extended int `json:"extended"`
			} `json:"polling_minutes"`
		} `json:"self_test"`
		Capabilities struct {
			SelfTests bool `json:"self_tests_supported"`
		} `json:"capabilities"`
	} `json:"ata_smart_data"`
	ATALog *struct {
		Standard struct {
			Table []struct {
				Type struct {
					Value int `json:"value"`
				} `json:"type"`
				Status struct {
					Value  int    `json:"value"`
					String string `json:"string"`
				} `json:"status"`
				Hours int64 `json:"lifetime_hours"`
			} `json:"table"`
		} `json:"standard"`
	} `json:"ata_smart_self_test_log"`
	NVMeAdmin *struct {
		SelfTest bool `json:"self_test"`
	} `json:"nvme_optional_admin_commands"`
	NVMeLog *struct {
		Current struct {
			Value int `json:"value"`
		} `json:"current_self_test_operation"`
		Percent int `json:"current_self_test_completion_percent"`
		Table   []struct {
			Code struct {
				Value int `json:"value"`
			} `json:"self_test_code"`
			Result struct {
				Value  int    `json:"value"`
				String string `json:"string"`
			} `json:"self_test_result"`
			Hours int64 `json:"power_on_hours"`
		} `json:"table"`
	} `json:"nvme_self_test_log"`
	SCSISeconds int `json:"scsi_extended_self_test_seconds"`
}

func (a smartAnswer) said() string {
	var s []string
	for _, m := range a.Smartctl.Messages {
		s = append(s, m.String)
	}
	return strings.Join(s, " ")
}

// asleep: smartctl -n standby left the drive alone.
func asleep(text string) bool {
	return strings.Contains(text, "in STANDBY") || strings.Contains(text, "in SLEEP")
}

// ataState and the two below turn a drive's result code into an outcome.
func ataState(v int) string {
	switch v >> 4 {
	case 0:
		return passed
	case 1, 2:
		return stopped
	case 4, 5, 6, 7, 8:
		return damaged
	case 15:
		return running
	}
	return other
}

func nvmeState(v int) string {
	switch v {
	case 0:
		return passed
	case 1, 2, 3, 4, 8, 9:
		return stopped
	case 6, 7:
		return damaged
	}
	return other
}

func scsiState(v int) string {
	switch v {
	case 0:
		return passed
	case 1, 2:
		return stopped
	case 4, 5, 6, 7:
		return damaged
	case 15:
		return running
	}
	return other
}

func testKind(code int) string {
	switch code & 0x7f {
	case 1, 5: // short, in the background or the foreground
		return "short"
	case 2, 6:
		return "long"
	}
	return ""
}

// parseSmart reads "smartctl -j -i -c -A -l selftest" into d.
func parseSmart(d *Disk, out []byte, code int) {
	d.Percent = -1
	var a smartAnswer
	if err := json.Unmarshal(out, &a); err != nil {
		d.Cannot = "smartctl's answer cannot be read."
		return
	}
	if code&3 != 0 {
		if asleep(a.said()) {
			d.Asleep = true
			return
		}
		d.Cannot = "smartctl cannot ask this disk (ex. a virtual disk, or a USB box that does not pass the question on)."
		if said := a.said(); said != "" {
			d.Cannot += " It says: " + clip(said, 200)
		}
		return
	}
	d.Hours = a.PowerOn.Hours
	add := func(kind, state, text string, hours int64) {
		if kind != "" {
			d.Log = append(d.Log, Test{kind, state, text, hours})
		}
	}
	const none = "This drive has no self-test."
	switch a.Device.Protocol {
	case "ATA":
		if a.ATA == nil || !a.ATA.Capabilities.SelfTests {
			d.Cannot = none
			return
		}
		st := a.ATA.SelfTest
		if st.Status.Value>>4 == 15 {
			d.Running = true
			if st.Status.Remaining != nil {
				d.Percent = 100 - *st.Status.Remaining
			}
		}
		d.ShortFor, d.LongFor = time.Duration(st.Polling.Short)*time.Minute, time.Duration(st.Polling.Extended)*time.Minute
		if a.ATALog != nil {
			for _, e := range a.ATALog.Standard.Table {
				add(testKind(e.Type.Value), ataState(e.Status.Value), e.Status.String, e.Hours)
			}
		}
	case "NVMe":
		if a.NVMeAdmin == nil || !a.NVMeAdmin.SelfTest || a.NVMeLog == nil {
			d.Cannot = none
			return
		}
		if a.NVMeLog.Current.Value != 0 {
			d.Running, d.Percent = true, a.NVMeLog.Percent
		}
		for _, e := range a.NVMeLog.Table {
			add(testKind(e.Code.Value), nvmeState(e.Result.Value), e.Result.String, e.Hours)
		}
	default: // SCSI and SAS
		if a.Support == nil || !a.Support.Available {
			d.Cannot = none
			return
		}
		d.LongFor = time.Duration(a.SCSISeconds) * time.Second
		var raw map[string]json.RawMessage
		if json.Unmarshal(out, &raw) != nil {
			return
		}
		for i := range 20 {
			var e struct {
				Code struct {
					Value int `json:"value"`
				} `json:"code"`
				Result struct {
					Value  int    `json:"value"`
					String string `json:"string"`
				} `json:"result"`
				PowerOn struct {
					Hours int64 `json:"hours"`
				} `json:"power_on_time"`
			}
			b, ok := raw[fmt.Sprintf("scsi_self_test_%d", i)]
			if !ok || json.Unmarshal(b, &e) != nil {
				break
			}
			if e.Result.Value == 15 {
				d.Running = true
				continue
			}
			add(testKind(e.Code.Value), scsiState(e.Result.Value), e.Result.String, e.PowerOn.Hours)
		}
	}
}

// disks asks every drive, and never wakes a sleeping one.
func disks(ctx context.Context) ([]Disk, error) {
	out, code, err := run(ctx, "lsblk", "-J", "-d", "-o", "NAME,TYPE,SERIAL,MODEL")
	if err == nil && code != 0 {
		err = fmt.Errorf("lsblk failed with status %d", code)
	}
	var list struct {
		Devices []struct {
			Name, Type, Serial, Model string
		} `json:"blockdevices"`
	}
	if err == nil {
		err = json.Unmarshal(out, &list)
	}
	if err != nil {
		return nil, fmt.Errorf("the list of disks cannot be read: %w", err)
	}
	var all []Disk
	seen := map[string]bool{}
	for _, b := range list.Devices {
		if b.Type != "disk" || !diskName.MatchString(b.Name) {
			continue
		}
		d := Disk{Dev: b.Name, Model: strings.TrimSpace(b.Model), Serial: strings.TrimSpace(b.Serial)}
		d.Key = d.Serial
		if d.Key == "" || seen[d.Key] { // some USB boxes give every drive the same serial
			d.Key += "@" + d.Dev
		}
		seen[d.Key] = true
		text, code, err := run(ctx, "smartctl", "-n", "standby", "-j", "-i", "-c", "-A", "-l", "selftest", "/dev/"+d.Dev)
		if missing(err) {
			return nil, errors.New("smartctl is not installed, so no self-test can be run or read")
		}
		if err != nil {
			d.Cannot, d.Percent = err.Error(), -1
		} else {
			parseSmart(&d, text, code)
		}
		all = append(all, d)
	}
	return all, nil
}

// powerOnHours asks an awake drive for its hours; 0 when it does not say.
func powerOnHours(ctx context.Context, dev string) int64 {
	out, _, err := run(ctx, "smartctl", "-n", "standby", "-j", "-A", "/dev/"+dev)
	var a smartAnswer
	if err != nil || json.Unmarshal(out, &a) != nil {
		return 0
	}
	return a.PowerOn.Hours
}

// startTest asks a drive for a self-test. With leaveAsleep a sleeping drive is left alone.
func startTest(ctx context.Context, dev, kind string, leaveAsleep bool) error {
	if !diskName.MatchString(dev) {
		return fmt.Errorf("%q is not a disk", plain(dev))
	}
	args := []string{"-j", "-t", map[string]string{"short": "short", "long": "long"}[kind], "/dev/" + dev}
	if leaveAsleep {
		args = append([]string{"-n", "standby"}, args...)
	}
	out, code, err := run(ctx, "smartctl", args...)
	if err != nil {
		return err
	}
	var a smartAnswer
	if e := json.Unmarshal(out, &a); e != nil && code == 0 {
		return fmt.Errorf("smartctl's answer cannot be read: %w", e)
	}
	// The higher bits tell of the drive's health, not that the start failed.
	if code&7 != 0 {
		if asleep(a.said()) {
			return errAsleep
		}
		return fmt.Errorf("the drive did not start the test (smartctl status %d): %s", code, clip(a.said(), 200))
	}
	return nil
}

var errAsleep = errors.New("the disk is asleep and was left so")
