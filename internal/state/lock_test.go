package state

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLockHelperProcess(t *testing.T) {
	path := os.Getenv("TM_LOCK_HELPER")
	if path == "" {
		t.Skip("helper process only")
	}
	if _, err := LockFor(path); err != nil {
		os.Stdout.WriteString("error " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Stdout.WriteString("locked\n")
	time.Sleep(time.Minute)
	os.Exit(0)
}

func TestLockRefusesASecondRunAndNamesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".tm", "state.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	first, err := LockFor(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = LockFor(path)
	var locked *LockedError
	if !errors.As(err, &locked) || !errors.Is(err, ErrLocked) {
		t.Fatalf("want a locked error, got %v", err)
	}
	if locked.PID != os.Getpid() || locked.Dir != filepath.Dir(path) || !strings.Contains(err.Error(), "pid ") {
		t.Fatalf("holder not named: %+v %v", locked, err)
	}
	first.Unlock()
	again, err := LockFor(path)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	again.Unlock()
}

func TestLockIsReleasedWhenTheHolderDies(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".tm", "state.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelperProcess$")
	cmd.Env = append(os.Environ(), "TM_LOCK_HELPER="+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	if strings.TrimSpace(line) != "locked" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper did not lock: %q", line)
	}
	_, err = LockFor(path)
	var locked *LockedError
	if !errors.As(err, &locked) || locked.PID != cmd.Process.Pid {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("want the helper named as holder, got %v", err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	l, err := LockFor(path)
	if err != nil {
		t.Fatalf("a killed run must not keep the lock: %v", err)
	}
	l.Unlock()
}

func TestLockUsesTheNearestDirectoryThatExists(t *testing.T) {
	dir := t.TempDir()
	if got := lockDir(filepath.Join(dir, "new", ".tm", "state.yml")); got != dir {
		t.Fatalf("lock dir %s, want %s", got, dir)
	}
}

func TestLockHolderNameLeavesArgumentsOut(t *testing.T) {
	saved := procRoot
	t.Cleanup(func() { procRoot = saved })
	procRoot = t.TempDir()
	cases := map[string]string{
		"/usr/local/bin/tm\x00install\x00--api-key\x00SECRET\x00": "tm install",
		"tm\x00--api-key\x00SECRET\x00update\x00":                 "tm update",
		"tm\x00--dir\x00/srv/x\x00":                               "tm",
	}
	for cmdline, want := range cases {
		if err := os.MkdirAll(filepath.Join(procRoot, "42"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(procRoot, "42", "cmdline"), []byte(cmdline), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := processName(42); got != want {
			t.Errorf("%q: got %q, want %q", cmdline, got, want)
		}
	}
}
