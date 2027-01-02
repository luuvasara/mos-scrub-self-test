// What the page shows, and the problems the notifications and the finder get.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Row is one pool or disk on the page.
type Row struct {
	id, name string

	Name        string `json:"name,omitempty"`
	Kind        string `json:"kind,omitempty"`
	ScheduledBy string `json:"scheduled_by,omitempty"`
	Model       string `json:"model,omitempty"`
	Serial      string `json:"serial,omitempty"`
	Key         string `json:"key,omitempty"`
	Dev         string `json:"dev,omitempty"`
	Level       string `json:"level"`
	Result      string `json:"result"`
	Todo        string `json:"todo,omitempty"`
	CanStart    bool   `json:"can_start,omitempty"`
	CanTest     bool   `json:"can_test,omitempty"`
	Hint        string `json:"hint,omitempty"` // the tooltip of the row's button
}

func (p Pool) resilvering() bool { return p.resilver }

func scrubWords(p Pool) (level, result, todo string) {
	sc := p.Scan
	on := ""
	if !sc.When.IsZero() {
		on = " (" + day(sc.When) + ")"
	}
	details := "zpool status -v " + p.Name
	if p.Kind == "Btrfs" {
		details = "btrfs scrub status " + p.At
	}
	if sc.DataErrors {
		return levelError, "ZFS names data errors in this pool that it could not repair: files are damaged.",
			"zpool status -v " + p.Name + " names the files; restore them from a backup, then scrub the pool and check the drives and cables."
	}
	switch sc.State {
	case never:
		return levelInfo, "Never scrubbed.", ""
	case running:
		left := "The pool gives no time estimate."
		if sc.Left != "" {
			left = sc.Left + " left."
		}
		return levelInfo, "A scrub runs now. " + left, ""
	case paused:
		return levelWarning, "A scrub is paused" + on + ": nothing is known about the rest of the pool.", "Start it again with Scrub now, or zpool scrub -s " + p.Name + " to stop it."
	case passed:
		took := ""
		if sc.Took > 0 {
			took = ", took " + spell(sc.Took)
		}
		return levelOK, "Last scrub" + on + ": no errors" + took + ".", ""
	case stopped:
		had := ""
		if sc.RepairedAs != "" {
			had = " Until then it had found: " + sc.RepairedAs + "."
		}
		return levelWarning, "The last scrub" + on + " was stopped before the end, so it says nothing about the whole pool." + had, "Scrub the pool again."
	case damaged:
		check := "Check the drives and cables; " + details + " says more."
		if p.Kind == "Btrfs" {
			if sc.Errors > 0 {
				return levelError, fmt.Sprintf("The last scrub%s found %d errors it could not repair: files are damaged.", on, sc.Errors), "Restore the damaged files from a backup; the system log names them. " + check
			}
			return levelWarning, fmt.Sprintf("The last scrub%s found damaged data and repaired it (%s).", on, sc.RepairedAs), check
		}
		if sc.Errors > 0 {
			return levelError, fmt.Sprintf("The last scrub%s left %d errors it could not repair: files are damaged.", on, sc.Errors), "zpool status -v " + p.Name + " names the files; restore them from a backup, then check the drives and cables."
		}
		return levelWarning, "The last scrub" + on + " found damaged data and repaired " + sc.RepairedAs + ".", check
	}
	return levelInfo, "The last read was not a scrub (ex. a resilver), or its result cannot be read.", ""
}

func (s *State) poolRows(l look) []Row {
	set, _, err := readSettings()
	var rows []Row
	for _, p := range l.pools {
		r := Row{id: "pool:" + p.Kind + ":" + p.Name, name: "pool " + p.Name, Name: p.Name, Kind: p.Kind}
		r.Level, r.Result, r.Todo = scrubWords(p)
		if p.Kind == "Btrfs" {
			r.ScheduledBy = "scheduled on MOS's Pools page, if at all"
		} else {
			r.ScheduledBy = "not scheduled"
			if err == nil && set.Scrub == 1 {
				r.ScheduledBy = "every month, by this plugin"
			} else if err == nil && set.Scrub > 1 {
				r.ScheduledBy = fmt.Sprintf("every %d months, by this plugin", set.Scrub)
			}
			r.CanStart = p.Scan.State != running && !p.resilvering()
			took := "How long it takes is not known until it runs; hours on a large pool."
			if d := s.Took[p.Name]; d > 0 {
				took = "The last one took " + spell(d) + "."
			}
			r.Hint = "Reads all data of the pool and checks it. " + took + " The server stays usable but is slower meanwhile."
		}
		if note := s.Note["scrub:"+p.Name]; note != "" && p.Kind == "ZFS" {
			r.Result += " " + note
		}
		rows = append(rows, r)
	}
	return rows
}

// testWords judges a drive's log, newest first: a fault stays until a newer test
// that covers it passes; a test that was stopped is never a success.
func testWords(log []Test) (level, result, todo string) {
	var fault *Test
	short, long := false, false
	for i, e := range log {
		if e.State != passed && e.State != damaged {
			continue
		}
		if e.Kind == "long" && !long {
			long = true
			if e.State == damaged {
				fault = &log[i]
			}
			short = short || e.State == passed
		} else if e.Kind == "short" && !short {
			short = true
			if e.State == damaged && fault == nil {
				fault = &log[i]
			}
		}
	}
	if fault != nil {
		return levelError, fmt.Sprintf("The %s self-test found a fault at %d power-on hours: %s.", fault.Kind, fault.Hours, plain(fault.Text)),
			"See that the backup is current and plan to replace the drive."
	}
	if len(log) == 0 {
		return levelInfo, "No self-test recorded.", ""
	}
	e := log[0]
	switch e.State {
	case passed:
		return levelOK, fmt.Sprintf("The last %s self-test passed, at %d power-on hours.", e.Kind, e.Hours), ""
	case stopped:
		return levelWarning, fmt.Sprintf("The last %s self-test was stopped before the end (%s), so it says nothing about the drive.", e.Kind, plain(e.Text)), "Run it again; a restart or a switch-off stops a test."
	}
	return levelWarning, fmt.Sprintf("The last %s self-test ended without a result: %s.", e.Kind, plain(e.Text)), "Run it again."
}

func (s *State) diskRows(l look) []Row {
	var rows []Row
	for _, d := range l.disks {
		r := Row{id: "disk:" + d.Key, name: "disk " + diskLabel(&d), Model: d.Model, Serial: d.Serial, Key: d.Key, Dev: d.Dev}
		kept := s.Disk[d.Key]
		switch {
		case d.Cannot != "":
			r.Level, r.Result = levelInfo, d.Cannot
			rows = append(rows, r)
			continue
		case d.Asleep && kept == nil:
			r.Level, r.Result = levelInfo, "Asleep, and left so: nothing read yet."
		case d.Asleep:
			r.Level, r.Result, r.Todo = testWords(kept.Log)
			r.Result = "Asleep, and left so. " + r.Result
		case d.Running:
			left := " The drive does not say how far it is."
			if d.Percent >= 0 {
				left = fmt.Sprintf(" %d%% done.", d.Percent)
			}
			r.Level, r.Result = levelInfo, "A self-test runs now."+left
		default:
			r.Level, r.Result, r.Todo = testWords(d.Log)
		}
		r.CanTest = !d.Running
		usually := "This drive gives no time estimate."
		if d.ShortFor > 0 {
			usually = "This drive says it takes " + spell(d.ShortFor) + "."
		} else if d.Asleep {
			usually = "A few minutes on most drives; a sleeping drive is not asked for its figure."
		}
		r.Hint = "The drive tests itself. " + usually + " It stays usable but is slower meanwhile."
		if d.LongFor > 0 {
			r.Result += " A long test takes this drive " + spell(d.LongFor) + "."
		} else if !d.Asleep {
			r.Result += " The drive gives no time estimate for a long test."
		}
		for _, kind := range []string{"short", "long"} {
			if note := s.Note[kind+":"+d.Key]; note != "" {
				r.Result += " " + note
			}
		}
		rows = append(rows, r)
	}
	return rows
}

// Problem is one entry of the results file.
type Problem struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	Level    string `json:"level"`
	Happened string `json:"happened"`
	Do       string `json:"do"`
}

// problems lists what is wrong. A scrub's or test's words hold no passing time,
// so that the same problem reads the same at the next run.
func (s *State) problems(l look) []Problem {
	list := []Problem{}
	add := func(key, head, level, happened, do string) {
		list = append(list, Problem{key, head, level, happened, do})
	}
	for _, p := range l.pools {
		level, result, todo := scrubWords(p)
		if (level == levelWarning && p.Scan.State != paused) || level == levelError {
			head := "Pool " + p.Name + ": damaged data"
			if p.Scan.State == stopped && level != levelError {
				head = "Pool " + p.Name + ": scrub not finished"
			}
			add("pool:"+p.Kind+":"+p.Name, head, level, result, todo)
		}
	}
	for _, d := range l.disks {
		kept := s.Disk[d.Key]
		if kept == nil || d.Running {
			continue
		}
		// A sleeping disk keeps its last answer.
		level, result, todo := testWords(kept.Log)
		if level == levelWarning || level == levelError {
			add("disk:"+d.Key, "Disk "+diskLabel(&d), level, result, todo)
		}
	}
	keys := make([]string, 0, len(s.Note))
	for k := range s.Note {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		// A sleeping disk that waits is the wished for behaviour, not a problem.
		if note := s.Note[k]; !strings.Contains(note, "the disk sleeps") {
			add("note:"+k, "a job did not run", levelWarning, note, "")
		}
	}
	return list
}

// answerPage is what "status" prints.
type answerPage struct {
	NowRunning string   `json:"now_running,omitempty"`
	Notes      []string `json:"notes"`
	Pools      []Row    `json:"pools"`
	Disks      []Row    `json:"disks"`
}

// status reads and writes nothing.
func status(ctx context.Context) answerPage {
	a := answerPage{Notes: []string{}, Pools: []Row{}, Disks: []Row{}}
	set, saved, err := readSettings()
	if err != nil {
		a.Notes = append(a.Notes, err.Error())
	}
	s, err := readState()
	if err != nil {
		a.Notes = append(a.Notes, "What was done before cannot be read: "+err.Error())
	}
	l := read(ctx)
	s.reconcile(l)
	a.Pools = append(a.Pools, s.poolRows(l)...)
	a.Disks = append(a.Disks, s.diskRows(l)...)
	what, err := busy(l)
	if err != nil {
		a.Notes = append(a.Notes, err.Error())
	}
	a.NowRunning = what
	if l.diskErr != nil {
		a.Notes = append(a.Notes, l.diskErr.Error())
	}
	if n := s.Note["missed"]; n != "" {
		a.Notes = append(a.Notes, n)
	}
	if saved && set.LeaveAsleep && set.Long > 0 {
		a.Notes = append(a.Notes, "A sleeping disk is not woken for its test: a disk that sleeps every night at "+set.Start+" is never tested.")
	}
	if saved {
		if b, err := os.ReadFile(filepath.Join(runDir, "seen")); err == nil {
			if t, err := time.Parse(time.RFC3339, string(b)); err == nil && now().Sub(t) > time.Hour {
				a.Notes = append(a.Notes, "The schedule last ran on "+day(t)+"; it should run every 15 minutes. Look at MOS's cron jobs, or save this page again.")
			}
		}
	}
	return a
}
