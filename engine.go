// What is due, what runs, what was found: one job at a time.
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

const (
	// window is how long after the start time a job may still be started.
	window = 4 * time.Hour
	// forget is how long a job may go on before it is given up as unknown.
	forget = 14 * 24 * time.Hour
)

const (
	levelOK      = "ok"
	levelInfo    = "info"
	levelWarning = "warning"
	levelError   = "error"
)

// Job is the scrub or self-test this program started and has not seen the end of.
type Job struct {
	Kind    string    `json:"kind"`   // scrub, short or long
	Target  string    `json:"target"` // pool name, or disk key
	Label   string    `json:"label"`
	Started time.Time `json:"started"`
	Hours   int64     `json:"hours,omitempty"` // the drive's power-on hours at the start
	// Before is how many tests of this kind the log already had from that hour.
	Before int `json:"before,omitempty"`
}

// sameHour counts the log's tests of the job's kind that ended in the hour it started in.
func (j *Job) sameHour(log []Test) (n int) {
	for _, e := range log {
		if e.Kind == j.Kind && (e.Hours-j.Hours)&0xffff == 0 {
			n++
		}
	}
	return n
}

// recorded says that the drive's log has the result of this job. It counts whole
// hours, so a test that was there from the hour of the start is not the new one.
func (j *Job) recorded(log []Test) bool {
	later := slices.ContainsFunc(log, func(e Test) bool {
		return e.Kind == j.Kind && since(e.Hours, j.Hours) && (j.Hours == 0 || (e.Hours-j.Hours)&0xffff != 0)
	})
	return later || j.Hours != 0 && j.sameHour(log) > j.Before
}

// Disk results are kept, since a sleeping disk is not asked.
type Kept struct {
	Label string `json:"label"`
	Log   []Test `json:"log,omitempty"`
}

// State is kept on the flash drive, and written only when it changes.
type State struct {
	Job  *Job                     `json:"job,omitempty"`
	Last map[string]time.Time     `json:"last"` // "scrub:tank", "short:SERIAL": the last start
	Took map[string]time.Duration `json:"took"` // the last whole scrub of a pool
	Disk map[string]*Kept         `json:"disks"`
	// Note says why a job was not run, or how one ended without a result.
	Note   map[string]string `json:"notes"`
	Told   map[string]string `json:"told"`             // problem key: what was told
	Window string            `json:"window,omitempty"` // the last night the schedule was seen running
}

func (s *State) init() {
	if s.Last == nil {
		s.Last = map[string]time.Time{}
	}
	if s.Took == nil {
		s.Took = map[string]time.Duration{}
	}
	if s.Disk == nil {
		s.Disk = map[string]*Kept{}
	}
	if s.Note == nil {
		s.Note = map[string]string{}
	}
	if s.Told == nil {
		s.Told = map[string]string{}
	}
}

func readState() (*State, error) {
	s := &State{}
	b, err := os.ReadFile(filepath.Join(pluginDir, "state.json"))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	} else if err == nil {
		if err = json.Unmarshal(b, s); err != nil {
			// A damaged file starts anew: the tools still have every result.
			*s, err = State{}, nil
		}
	}
	s.init()
	return s, err
}

func (s *State) write() error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(pluginDir, "state.json"), b, 0o600)
}

// look is what one reading of the server found.
type look struct {
	pools             []Pool
	disks             []Disk
	poolsErr, diskErr error
}

func read(ctx context.Context) look {
	var l look
	l.pools, l.poolsErr = pools(ctx)
	l.disks, l.diskErr = disks(ctx)
	return l
}

func (l look) pool(name string) *Pool {
	for i := range l.pools {
		if l.pools[i].Name == name && l.pools[i].Kind == "ZFS" {
			return &l.pools[i]
		}
	}
	return nil
}

func (l look) disk(key string) *Disk {
	for i := range l.disks {
		if l.disks[i].Key == key {
			return &l.disks[i]
		}
	}
	return nil
}

func diskLabel(d *Disk) string { return strings.TrimSpace(d.Model + " " + d.Serial) }

// reconcile takes in what the tools say and ends the job that is over. It works
// the same after a restart: the tools, not this program, know what runs.
func (s *State) reconcile(l look) {
	for i := range l.disks {
		d := &l.disks[i]
		if !d.Asleep && d.Cannot == "" {
			s.Disk[d.Key] = &Kept{Label: diskLabel(d), Log: d.Log}
		}
	}
	for _, p := range l.pools {
		if p.Kind == "ZFS" && (p.Scan.State == passed || p.Scan.State == damaged) {
			s.Took[p.Name] = p.Scan.Took
		}
	}
	t := now()
	// A clock that was set back must not put jobs off for years.
	for k, v := range s.Last {
		if v.After(t.Add(time.Hour)) {
			s.Last[k] = t
		}
	}
	j := s.Job
	if j == nil {
		return
	}
	if j.Started.After(t.Add(time.Hour)) {
		j.Started = t
	}
	key := j.Kind + ":" + j.Target
	end := func(note string) {
		if note == "" {
			delete(s.Note, key)
		} else {
			s.Note[key] = note
		}
		s.Job = nil
	}
	if t.Sub(j.Started) > forget {
		end(fmt.Sprintf("The %s of %s started on %s was not seen to end: its result is unknown.", jobName(j.Kind), j.Label, day(j.Started)))
		return
	}
	if j.Kind == "scrub" {
		p := l.pool(j.Target)
		switch {
		case p == nil && l.poolsErr == nil:
			end(fmt.Sprintf("Pool %s was gone before its scrub ended: the result is unknown.", j.Label))
		case p == nil || p.Scan.State == running:
		case p.Scan.State == other && l.poolsErr != nil: // not read this time
		case p.Scan.State == other:
			end(fmt.Sprintf("The scrub of %s was overtaken by a resilver: it has no result.", j.Label))
		default:
			end("")
		}
		return
	}
	d := l.disk(j.Target)
	switch {
	case d == nil && l.diskErr == nil:
		end(fmt.Sprintf("%s was gone before its self-test ended: the result is unknown.", j.Label))
	case d == nil || d.Asleep || d.Cannot != "" || d.Running:
	case j.recorded(d.Log):
		end("")
	case t.Sub(j.Started) < 2*time.Minute: // the drive may not say yet that it runs
	default:
		end(fmt.Sprintf("%s recorded no result for the %s self-test started on %s.", j.Label, j.Kind, day(j.Started)))
	}
}

// since says that a log entry's hour is not before the start's; drives count
// the hours of the log in 16 bits.
func since(entry, start int64) bool { return start == 0 || (entry-start)&0xffff < 0x8000 }

func day(t time.Time) string { return t.Format("2 Jan 2006 15:04") }

func jobName(kind string) string {
	if kind == "scrub" {
		return "scrub"
	}
	return kind + " self-test"
}

// busy names what reads the disks now; empty: nothing does.
func busy(l look) (string, error) {
	for _, p := range l.pools {
		switch {
		case p.Scan.State == running:
			return "A scrub runs on the pool " + p.Name + ".", nil
		case p.Kind == "ZFS" && p.Scan.State == other && p.resilvering():
			return "A resilver runs on the pool " + p.Name + ".", nil
		case p.Balance:
			return "A balance or a disk replacement runs on the pool " + p.Name + ".", nil
		}
	}
	for _, d := range l.disks {
		if d.Running {
			done := ""
			if d.Percent >= 0 {
				done = fmt.Sprintf(" %d%% done.", d.Percent)
			}
			return "A self-test runs on " + diskLabel(&d) + "." + done, nil
		}
	}
	work, err := otherWork()
	if err != nil {
		return "", err
	}
	// Not knowing about a pool is no reason to start a second reading.
	if work == "" && l.poolsErr != nil {
		return "", fmt.Errorf("the pools cannot all be read, so nothing is started: %w", l.poolsErr)
	}
	return work, nil
}

// ---- switching off

// nextOff is when the Power schedule plugin, if there, switches the server off next.
func nextOff(after time.Time) time.Time {
	var c struct {
		Enabled bool `json:"enabled"`
		Days    map[string]struct {
			Off string `json:"off"`
		} `json:"days"`
	}
	b, err := os.ReadFile(powerFile)
	if err != nil || json.Unmarshal(b, &c) != nil || !c.Enabled {
		return time.Time{}
	}
	days := []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	for i := 0; i <= 8; i++ {
		d := after.AddDate(0, 0, i)
		s := c.Days[days[d.Weekday()]].Off
		if !clockTime.MatchString(s) {
			continue
		}
		hh, _ := strconv.Atoi(s[:2])
		mm, _ := strconv.Atoi(s[3:])
		if t := time.Date(d.Year(), d.Month(), d.Day(), hh, mm, 0, 0, d.Location()); t.After(after) {
			return t
		}
	}
	return time.Time{}
}

// ---- what is due

type due struct {
	kind, target, label string
	since               time.Time // zero: never started
}

// later is when a job started at t is due again. Half a day less, so that it
// stays on the same kind of night.
func later(t time.Time, set Settings, kind string) time.Time {
	switch kind {
	case "scrub":
		t = t.AddDate(0, set.Scrub, 0)
	case "short":
		t = t.AddDate(0, 0, 7*set.Short)
	default:
		t = t.AddDate(0, set.Long, 0)
	}
	return t.Add(-12 * time.Hour)
}

// jobs lists what is due: scrubs first, then short and long self-tests, each the
// one waiting longest first. A job missed many times is in the list once.
func (s *State) jobs(set Settings, l look, t time.Time) []due {
	var list []due
	add := func(kind, target, label string) {
		last := s.Last[kind+":"+target]
		if last.IsZero() || !t.Before(later(last, set, kind)) {
			list = append(list, due{kind, target, label, last})
		}
	}
	if set.Scrub > 0 {
		for _, p := range l.pools {
			if p.Kind == "ZFS" {
				add("scrub", p.Name, p.Name)
			}
		}
	}
	for _, d := range l.disks {
		if d.Cannot != "" {
			continue
		}
		if set.Short > 0 {
			add("short", d.Key, diskLabel(&d))
		}
		if set.Long > 0 {
			add("long", d.Key, diskLabel(&d))
		}
	}
	rank := map[string]int{"scrub": 0, "short": 1, "long": 2}
	slices.SortStableFunc(list, func(a, b due) int {
		if a.kind != b.kind {
			return rank[a.kind] - rank[b.kind]
		}
		return a.since.Compare(b.since)
	})
	return list
}

// estimate is how long a job takes, or 0 when nothing says.
func (s *State) estimate(kind, target string, l look) time.Duration {
	if kind == "scrub" {
		return s.Took[target]
	}
	d := l.disk(target)
	switch {
	case d == nil:
		return 0
	case kind == "short":
		return d.ShortFor
	}
	return d.LongFor
}

// start begins one job now. The job is written down before the tool is called.
func (s *State) start(ctx context.Context, set Settings, l look, kind, target, label string) error {
	t := now()
	job := &Job{Kind: kind, Target: target, Label: label, Started: t}
	if d := l.disk(target); kind != "scrub" && d != nil {
		job.Hours = d.Hours
	}
	key := kind + ":" + target
	before, last := s.Job, s.Last[key]
	undo := func() {
		s.Job = before
		if last.IsZero() {
			delete(s.Last, key)
		} else {
			s.Last[key] = last
		}
	}
	// The start is kept with the job: after a power cut it is not started again at once.
	s.Job, s.Last[key] = job, t
	if err := s.write(); err != nil {
		undo()
		return err
	}
	var err error
	if kind == "scrub" {
		var out []byte
		var code int
		if !poolName.MatchString(target) {
			err = fmt.Errorf("%q is not a pool", plain(target))
		} else if out, code, err = run(ctx, "zpool", "scrub", target); err == nil && code != 0 {
			err = fmt.Errorf("zpool did not start the scrub (status %d): %s", code, clip(strings.TrimSpace(string(out)), 200))
		}
	} else {
		d := l.disk(target)
		if d == nil {
			err = errors.New("that disk is not there")
		} else {
			err = startTest(ctx, d.Dev, kind, set.LeaveAsleep)
		}
	}
	if err != nil {
		undo()
		return errors.Join(err, s.write())
	}
	delete(s.Note, key)
	// A disk that was asleep told no hours; without them an older log entry
	// would pass for this test's result. It is awake now.
	if d := l.disk(target); kind != "scrub" && d != nil && job.Hours == 0 {
		job.Hours = powerOnHours(ctx, d.Dev)
	}
	if d := l.disk(target); kind != "scrub" && d != nil {
		log := d.Log
		if k := s.Disk[target]; len(log) == 0 && k != nil {
			log = k.Log // a sleeping disk tells nothing: what it said last
		}
		job.Before = job.sameHour(log)
	}
	return nil
}

// tooLong says why a job would not end before the server switches off; empty when
// it would, or when nothing says how long it takes.
func (s *State) tooLong(kind, target string, l look, t time.Time) string {
	est, off := s.estimate(kind, target, l), nextOff(t)
	if off.IsZero() || est <= 0 || !t.Add(est).After(off) {
		return ""
	}
	return fmt.Sprintf("it takes about %s and the server switches off at %s", spell(est), off.Format("15:04"))
}

// schedule starts the first due job that can start now.
func (s *State) schedule(ctx context.Context, set Settings, l look) error {
	t := now()
	for _, d := range s.jobs(set, l, t) {
		key := d.kind + ":" + d.target
		if why := s.tooLong(d.kind, d.target, l, t); why != "" {
			s.Note[key] = fmt.Sprintf("The %s of %s was not started: %s.", jobName(d.kind), d.label, why)
			continue
		}
		if disk := l.disk(d.target); d.kind != "scrub" && disk != nil && disk.Asleep && set.LeaveAsleep {
			s.Note[key] = fmt.Sprintf("The %s of %s waits: the disk sleeps and is left so. It is tried again next night.", jobName(d.kind), d.label)
			continue
		}
		err := s.start(ctx, set, l, d.kind, d.target, d.label)
		if errors.Is(err, errAsleep) {
			s.Note[key] = fmt.Sprintf("The %s of %s waits: the disk sleeps and is left so. It is tried again next night.", jobName(d.kind), d.label)
			continue
		}
		if err != nil {
			s.Note[key] = fmt.Sprintf("The %s of %s could not be started: %v.", jobName(d.kind), d.label, err)
			s.Last[key] = t // tried again when next due, not every 15 minutes
		}
		return nil
	}
	return nil
}

// spell says a duration in words a person would use.
func spell(d time.Duration) string {
	switch {
	case d < 90*time.Second:
		return "a minute"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Round(time.Minute).Minutes()))
	}
	return fmt.Sprintf("%d hours", int(d.Round(time.Hour).Hours()))
}

// nightOf is the date of the window that t is in, or of the last one that closed.
func nightOf(start string, t time.Time) (night time.Time, inside bool) {
	hh, _ := strconv.Atoi(start[:2])
	mm, _ := strconv.Atoi(start[3:])
	at := time.Date(t.Year(), t.Month(), t.Day(), hh, mm, 0, 0, t.Location())
	if at.After(t) {
		at = at.AddDate(0, 0, -1)
	}
	return at, t.Sub(at) < window
}

const stamp = "2006-01-02"

// missed notes a night on which the schedule did not run although a job was due.
func (s *State) missed(set Settings, l look, t time.Time) {
	night, inside := nightOf(set.Start, t)
	closed := night
	if inside {
		closed = night.AddDate(0, 0, -1)
	}
	// Also after a clock that was set back, or no night would be missed until it caught up.
	if s.Window == "" || s.Window > night.Format(stamp) {
		s.Window = closed.Format(stamp)
	}
	if s.Window < closed.Format(stamp) {
		var names []string
		for _, d := range s.jobs(set, l, closed) {
			if !d.since.IsZero() {
				names = append(names, jobName(d.kind)+" of "+d.label)
			}
		}
		if len(names) > 0 {
			s.Note["missed"] = fmt.Sprintf("The server was off or the schedule stopped at %s on %s. Due then: %s. It runs on one of the next nights, one at a time.",
				set.Start, closed.Format("2 Jan"), strings.Join(names, ", "))
		}
		s.Window = closed.Format(stamp)
	}
	if inside {
		if s.Window < night.Format(stamp) {
			s.drop(l)
		}
		s.Window = night.Format(stamp)
		if len(s.jobs(set, l, t)) == 0 {
			delete(s.Note, "missed")
		}
	}
}

// drop forgets, once a night and only after it was told, what was noted about a
// pool or disk that is not there any more.
func (s *State) drop(l look) {
	for key := range s.Note {
		kind, target, ok := strings.Cut(key, ":")
		gone := ok && ((kind == "scrub" && l.poolsErr == nil && l.pool(target) == nil) ||
			(kind != "scrub" && l.diskErr == nil && l.disk(target) == nil))
		if gone && s.Told["note:"+key] != "" {
			delete(s.Note, key)
		}
	}
}

// tick is the run cron makes every 15 minutes.
func tick(ctx context.Context) error {
	release, ok, err := lock(0)
	if err != nil || !ok {
		return err
	}
	defer release()
	set, saved, setErr := readSettings()
	if !saved && setErr == nil {
		return nil
	}
	s, err := readState()
	if err != nil {
		return err
	}
	l := read(ctx)
	s.reconcile(l)
	t := now()
	if setErr == nil {
		s.missed(set, l, t)
		if _, inside := nightOf(set.Start, t); inside && s.Job == nil {
			what, err := busy(l)
			if err != nil {
				return errors.Join(err, s.finish(l))
			}
			if what == "" {
				if err := s.schedule(ctx, set, l); err != nil {
					return err
				}
			}
		}
	}
	return errors.Join(setErr, s.finish(l), os.WriteFile(filepath.Join(runDir, "seen"), []byte(t.Format(time.RFC3339)), 0o600))
}

// when is what differs between two readings that found the same thing: the date
// of the scrub, the drive's hour of the test.
var when = regexp.MustCompile(` \(\d{1,2} \w{3} \d{4} \d\d:\d\d\)| at \d+ power-on hours`)

// finish tells what is new, and writes the results file and the state.
func (s *State) finish(l look) error {
	problems := s.problems(l)
	var errs []error
	sent := 0
	send := func(head, message, priority string) bool {
		if sent >= 8 { // the rest at the next run
			return false
		}
		if err := notify(head, message, priority); err != nil {
			errs = append(errs, err)
			return false
		}
		sent++
		return true
	}
	open := map[string]bool{}
	for _, p := range problems {
		open[p.Key] = true
		sign := p.Level + " " + when.ReplaceAllString(p.Happened, "")
		if s.Told[p.Key] == sign {
			continue
		}
		priority := map[string]string{levelError: "alert", levelWarning: "warning"}[p.Level]
		if send(title+": "+p.Title, p.Happened+" "+p.Do, priority) {
			s.Told[p.Key] = sign
		}
	}
	// Well again only when a good result says so, not when a thing is not seen.
	for _, r := range append(s.poolRows(l), s.diskRows(l)...) {
		if _, told := s.Told[r.id]; told && !open[r.id] && r.Level == levelOK {
			if send(title+": "+r.name+" is well again", r.Result, "normal") {
				delete(s.Told, r.id)
			}
		}
	}
	for key := range s.Told {
		if strings.HasPrefix(key, "note:") && !open[key] {
			delete(s.Told, key)
		}
	}
	return errors.Join(append(errs, s.writeResults(problems, l), s.write())...)
}

// gone is added to a finding whose pool or disk is not listed any more.
const gone = " It is not there now, so it cannot be checked. If you took it out on purpose, ignore this finding in Server Checkup."

// writeResults writes the open problems. What was told and has not had a good
// result since stays, also when it cannot be read or is not there: leaving it
// out would say that it is mended.
func (s *State) writeResults(problems []Problem, l look) error {
	path := filepath.Join(pluginDir, "results.json")
	var old struct{ Problems []Problem }
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &old)
	}
	// A damaged file is written anew, unless something could not be read now:
	// then what it held would be lost.
	if err != nil && !errors.Is(err, fs.ErrNotExist) && (l.poolsErr != nil || l.diskErr != nil) {
		return fmt.Errorf("%s was left as it is, as it cannot be read: %w", path, err)
	}
	rows := map[string]string{} // id: level
	for _, r := range append(s.poolRows(l), s.diskRows(l)...) {
		rows[r.id] = r.Level
	}
	for _, p := range old.Problems {
		pool, disk := strings.HasPrefix(p.Key, "pool:"), strings.HasPrefix(p.Key, "disk:")
		level, there := rows[p.Key]
		unread := l.poolsErr != nil && pool || l.diskErr != nil && disk
		_, told := s.Told[p.Key]
		if !(pool || disk) || !(unread || told) || level == levelOK ||
			slices.ContainsFunc(problems, func(q Problem) bool { return q.Key == p.Key }) {
			continue
		}
		if there || !unread { // a pool can be listed although another one could not be read
			p.Happened = strings.TrimSuffix(p.Happened, gone)
			if !there {
				p.Happened += gone
			}
		}
		problems = append(problems, p)
	}
	b, err = json.MarshalIndent(map[string]any{"version": 1, "problems": problems}, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(path, append(b, '\n'), 0o644)
}

// startNow is a button on the page.
func startNow(ctx context.Context, action, which string) error {
	release, ok, err := lock(20 * time.Second)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the program is busy reading the disks; try again in a minute")
	}
	defer release()
	set, _, err := readSettings()
	if err != nil {
		return err
	}
	s, err := readState()
	if err != nil {
		return err
	}
	l := read(ctx)
	s.reconcile(l)
	kind, label := "scrub", which
	if action == "test-short" {
		kind = "short"
		d := l.disk(which)
		switch {
		case d == nil:
			return errors.Join(l.diskErr, fmt.Errorf("there is no disk %q", plain(which)))
		case d.Cannot != "":
			return errors.New(d.Cannot)
		case d.Asleep && set.LeaveAsleep:
			return errors.New("the disk is asleep and is left so. To wake it, switch \"Leave sleeping disks asleep\" off and save, then start the test")
		}
		label = diskLabel(d)
	} else if l.pool(which) == nil {
		return errors.Join(l.poolsErr, fmt.Errorf("there is no ZFS pool %q", plain(which)))
	}
	what, err := busy(l)
	if err != nil {
		return err
	}
	if what == "" && s.Job != nil {
		what = "The " + jobName(s.Job.Kind) + " of " + s.Job.Label + " is not over."
	}
	if what != "" {
		return errors.New("one thing at a time, so nothing was started. " + what)
	}
	if why := s.tooLong(kind, which, l, now()); why != "" {
		return fmt.Errorf("nothing was started: %s. Start it earlier, or change the switch-off time in Power schedule", why)
	}
	if err := s.start(ctx, set, l, kind, which, label); err != nil {
		return errors.Join(err, s.write())
	}
	// The result is read and told by the schedule; a button press sets it up.
	return errors.Join(s.write(), writeCron(true))
}
