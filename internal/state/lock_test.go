package state

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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

func TestLockCreatesTheStateDirectoryBeforeLocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", ".tm", "state.yml")
	first, err := LockFor(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Unlock()
	fi, err := os.Stat(filepath.Join(filepath.Dir(path), lockName))
	if err != nil {
		t.Fatalf("no lock file in the state directory: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock file mode %v, want 0600", fi.Mode().Perm())
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LockFor(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("a second run got the lock after the state directory was created: %v", err)
	}
}

func TestLockIgnoresOthersHoldingTheDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".tm", "state.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	l, err := LockFor(path)
	if err != nil {
		t.Fatalf("a lock on the readable directory blocked tm: %v", err)
	}
	l.Unlock()
}

func TestLockRefusesUnsafeLockFiles(t *testing.T) {
	cases := map[string]func(t *testing.T, lock, outside string){
		"symbolic link": func(t *testing.T, lock, outside string) {
			if err := os.Symlink(outside, lock); err != nil {
				t.Fatal(err)
			}
		},
		"not a plain file": func(t *testing.T, lock, outside string) {
			if err := os.Link(outside, lock); err != nil {
				t.Fatal(err)
			}
		},
		"other users": func(t *testing.T, lock, outside string) {
			if err := os.WriteFile(lock, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(lock, 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	for want, setup := range cases {
		t.Run(want, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".tm", "state.yml")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), "target")
			if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			setup(t, filepath.Join(filepath.Dir(path), lockName), outside)
			l, err := LockFor(path)
			if err == nil {
				l.Unlock()
				t.Fatal("tm locked an unsafe lock file")
			}
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q does not say %q", err, want)
			}
		})
	}
}

func TestLockOwnerRule(t *testing.T) {
	cases := []struct {
		owner, euid, dir uint32
		ok               bool
	}{
		{0, 1000, 1000, true},
		{1000, 1000, 0, true},
		{1000, 0, 1000, true},
		{1001, 1000, 1000, false},
		{1001, 0, 1000, false},
		{1001, 0, 0, false},
	}
	for _, c := range cases {
		if got := lockOwnerAllowed(c.owner, c.euid, c.dir); got != c.ok {
			t.Errorf("owner %d euid %d dir %d: got %v", c.owner, c.euid, c.dir, got)
		}
	}
}

func TestLockRefusesADirectoryOfAnotherUser(t *testing.T) {
	saved := lockPrivileged
	t.Cleanup(func() { lockPrivileged = saved })
	lockPrivileged = func(string) bool { return true }
	if os.Geteuid() == 0 {
		t.Skip("needs a regular user")
	}
	path := filepath.Join(t.TempDir(), ".tm", "state.yml")
	if _, err := LockFor(path); err == nil || !strings.Contains(err.Error(), "another user") {
		t.Fatalf("got %v", err)
	}
}

func TestLockCreatesTheFileWithSudoWithoutReplacingIt(t *testing.T) {
	saved := runLockPrivilege
	t.Cleanup(func() { runLockPrivilege = saved })
	var ran []string
	runLockPrivilege = func(name string, args ...string) error {
		ran = append(ran, name)
		for _, d := range []string{"/usr/bin", "/bin"} {
			if _, err := os.Stat(filepath.Join(d, name)); err == nil {
				return exec.Command(filepath.Join(d, name), args...).Run()
			}
		}
		t.Skipf("%s not found", name)
		return nil
	}
	dir := t.TempDir()
	path := filepath.Join(dir, lockName)
	euid := uint32(os.Geteuid())
	if err := prepareLockAsUser(path, euid); err != nil {
		t.Fatal(err)
	}
	if strings.Join(ran, ",") != "install,ln,rm" {
		t.Fatalf("ran %v", ran)
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode().Perm() != 0o600 || !fi.Mode().IsRegular() {
		t.Fatalf("lock file %v %v", fi, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("left %d entries behind", len(entries))
	}
	ran = nil
	if err := prepareLockAsUser(path, euid); err != nil || len(ran) != 0 {
		t.Fatalf("an existing own lock file was touched: %v %v", ran, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), path); err != nil {
		t.Fatal(err)
	}
	if err := prepareLockAsUser(path, euid); err == nil {
		t.Fatal("a symbolic link was accepted")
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
