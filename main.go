// Scheduled ZFS scrubs and disk self-tests, one at a time, and what scrubs and
// self-tests found, read from the tools themselves.
// usage: mos-NAME status | tick | scrub POOL | test-short SERIAL | schedule | remove
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The places the program uses; tests point them elsewhere.
var (
	pluginDir  = "/boot/optional/plugins/" + slug // settings, state and results: kept over a restart
	runDir     = "/var/lib/" + command            // in memory
	ownLog     = "/var/log/" + command + ".log"
	cronFile   = "/boot/config/system/cron.json"
	cronUpdate = "/usr/local/bin/mos-cron_update"
	socket     = "/var/run/mos-notify.sock"
	mountsFile = "/proc/self/mounts"
	procDir    = "/proc"
	snapraid   = "/run/snapraid"
	powerFile  = "/boot/optional/plugins/power-schedule/settings.json"
)

var now = time.Now

// Settings is the file the page saves. All jobs are off until the user turns them on.
type Settings struct {
	Scrub       int    `json:"scrub"` // months between ZFS scrubs, 0 off
	Short       int    `json:"short"` // weeks between short self-tests, 0 off
	Long        int    `json:"long"`  // months between long self-tests, 0 off
	Start       string `json:"start"` // HH:MM
	LeaveAsleep bool   `json:"leave_asleep"`
}

func defaultSettings() Settings { return Settings{Start: "02:00", LeaveAsleep: true} }

var clockTime = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// readSettings answers saved=false while the page was never saved.
func readSettings() (set Settings, saved bool, err error) {
	set = defaultSettings()
	b, err := os.ReadFile(filepath.Join(pluginDir, "settings.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return set, false, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &set)
	}
	if err == nil {
		switch {
		case !slices.Contains([]int{0, 1, 2, 3}, set.Scrub):
			err = errors.New("scrub must be 0 (off), 1, 2 or 3 months")
		case !slices.Contains([]int{0, 1, 2}, set.Short):
			err = errors.New("short must be 0 (off), 1 or 2 weeks")
		case !slices.Contains([]int{0, 1, 3, 6}, set.Long):
			err = errors.New("long must be 0 (off), 1, 3 or 6 months")
		case !clockTime.MatchString(set.Start):
			err = errors.New("the start time must look like 02:00")
		}
	}
	if err != nil {
		return defaultSettings(), true, fmt.Errorf("the settings cannot be used, so nothing is started; save the page again: %w", err)
	}
	return set, true, nil
}

// What one program gets: its time, and a little more for it to be gone after the kill.
var (
	runLimit  = 30 * time.Second
	reapLimit = 5 * time.Second
	kill      = func(c *exec.Cmd) error { return c.Process.Kill() }
	wait      = (*exec.Cmd).Wait
)

// run starts a program and returns its standard output and exit status; err is
// set only when it could not run or did not end in time. No shell is involved.
var run = execRun

// execRun does not wait for a program that the kill does not end, ex. one stuck
// in the kernel on a dead disk. It is noted, and not started again while it lives.
func execRun(ctx context.Context, name string, args ...string) ([]byte, int, error) {
	line := strings.Join(append([]string{name}, args...), "\x00") + "\x00"
	note := filepath.Join(runDir, fmt.Sprintf("stuck-%x", sha256.Sum256([]byte(line))))
	if pid, err := os.ReadFile(note); err == nil {
		if now, err := os.ReadFile(filepath.Join(procDir, string(pid), "cmdline")); err == nil && string(now) == line {
			return nil, -1, fmt.Errorf("an earlier %s has still not ended (process %s), so it is not started again", name, pid)
		}
		if err := os.Remove(note); err != nil {
			return nil, -1, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, runLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Cancel = func() error { return kill(cmd) }
	cmd.WaitDelay = 2 * time.Second // nor for a child of it that keeps the output open
	if err := cmd.Start(); err != nil {
		return nil, -1, err
	}
	pid, waited, done := cmd.Process.Pid, wait, make(chan error, 1)
	go func() { done <- waited(cmd) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(runLimit + reapLimit):
		late := fmt.Errorf("%s gave no answer within %v and could not be ended", name, runLimit)
		if err := os.MkdirAll(runDir, 0o700); err != nil {
			return nil, -1, errors.Join(late, err)
		}
		return nil, -1, errors.Join(late, os.WriteFile(note, []byte(strconv.Itoa(pid)), 0o600))
	}
	out := stdout.Bytes()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return out, -1, fmt.Errorf("%s gave no answer within %v", name, runLimit)
	case errors.As(err, &exit):
		if len(out) == 0 {
			out = stderr.Bytes()
		}
		return out, exit.ExitCode(), nil
	case err != nil:
		return out, -1, err
	}
	return out, 0, nil
}

// missing says that a program is not installed.
func missing(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)
}

// lock takes the one lock of the program; ok is false if another run holds it.
func lock(wait time.Duration) (release func(), ok bool, err error) {
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(filepath.Join(runDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	for end := time.Now().Add(wait); ; {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, true, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(end) {
			f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				err = nil
			}
			return nil, false, err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// replaceFile writes a whole file or nothing, and leaves an equal one alone:
// the settings' folder is on the flash drive.
func replaceFile(path string, b []byte, mode os.FileMode) error {
	if old, err := os.ReadFile(path); err == nil && string(old) == string(b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "new-*."+command)
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

// plain keeps a name from a drive or a pool from being more than text where
// the message ends up: no control characters and no angle brackets.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == '<' || r == '>' {
			return ' '
		}
		return r
	}, s)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n-3], "") + "..."
}

// notify hands MOS's notification service one message.
var notify = func(head, message, priority string) error {
	c, err := net.DialTimeout("unix", socket, 3*time.Second)
	if err != nil {
		return fmt.Errorf("notification not sent: %w", err)
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(map[string]string{"title": clip(plain(head), 120), "message": clip(plain(message), 600), "priority": priority}); err != nil {
		return err
	}
	_, err = io.WriteString(c, b.String())
	return err
}

// writeCron puts the plugin's own entry into MOS's cron list, or removes it.
// Other entries are kept.
func writeCron(on bool) error {
	if err := os.MkdirAll(filepath.Dir(cronFile), 0o755); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(cronFile))
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	list := []map[string]any{}
	b, err := os.ReadFile(cronFile)
	if err == nil && len(strings.TrimSpace(string(b))) > 0 {
		err = json.Unmarshal(b, &list)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the schedule was not changed, as MOS's cron list %s cannot be read: %w. Repair that file, then save again", cronFile, err)
	}
	entry := map[string]any{"id": command, "name": title, "schedule": "*/15 * * * *", "enabled": true, "scriptPath": nil,
		"command": "/usr/bin/plugins/" + command + " tick >> " + ownLog + " 2>&1"}
	i := slices.IndexFunc(list, func(e map[string]any) bool { return e["id"] == command })
	same := on && i >= 0 && list[i]["command"] == entry["command"] && list[i]["schedule"] == entry["schedule"] && list[i]["enabled"] == true
	if !same && (on || i >= 0) {
		list = slices.DeleteFunc(list, func(e map[string]any) bool { return e["id"] == command })
		if on {
			list = append(list, entry)
		}
		if list == nil {
			list = []map[string]any{}
		}
		b, err := json.MarshalIndent(list, "", "  ")
		if err != nil {
			return err
		}
		if err := replaceFile(cronFile, append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	// Also when nothing changed: MOS may not have taken the list the last time.
	_, code, err := run(context.Background(), cronUpdate)
	if err != nil || code != 0 {
		return errors.Join(fmt.Errorf("%s failed (status %d)", cronUpdate, code), err)
	}
	return nil
}

func dispatch(ctx context.Context, out io.Writer, args []string) error {
	usage := errors.New("usage: " + command + " status | tick | scrub POOL | test-short SERIAL | schedule | remove")
	if len(args) == 0 {
		return usage
	}
	show := func(v any) error { return json.NewEncoder(out).Encode(v) }
	ok := map[string]bool{"ok": true}
	switch {
	case args[0] == "status" && len(args) == 1:
		return show(status(ctx))
	case args[0] == "tick" && len(args) == 1:
		return tick(ctx)
	case (args[0] == "scrub" || args[0] == "test-short") && len(args) == 2:
		if err := startNow(ctx, args[0], args[1]); err != nil {
			return err
		}
		return show(ok)
	case args[0] == "schedule" && len(args) == 1:
		// At install and at boot: nothing until the page was saved once.
		if _, saved, err := readSettings(); !saved && err == nil {
			return show(ok)
		}
		if err := writeCron(true); err != nil {
			return err
		}
		return show(ok)
	case args[0] == "remove" && len(args) == 1:
		logErr := os.Remove(ownLog)
		if errors.Is(logErr, fs.ErrNotExist) {
			logErr = nil
		}
		if err := errors.Join(writeCron(false), os.RemoveAll(runDir), logErr); err != nil {
			return err
		}
		return show(ok)
	}
	return usage
}

func main() {
	// MOS starts plugins and cron jobs with a short PATH.
	err := errors.Join(os.Setenv("PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"), os.Setenv("LC_ALL", "C"))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	if err == nil {
		err = dispatch(ctx, os.Stdout, os.Args[1:])
	}
	stop()
	if err != nil {
		// MOS drops standard output when a command fails.
		if e := json.NewEncoder(os.Stderr).Encode(map[string]string{"error": err.Error()}); e != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}
