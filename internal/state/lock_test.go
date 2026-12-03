package state

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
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
	d := openDir(t, dir)
	if err := prepareLockAsUser(d, path, euid); err != nil {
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
	if err := prepareLockAsUser(d, path, euid); err != nil || len(ran) != 0 {
		t.Fatalf("an existing own lock file was touched: %v %v", ran, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), path); err != nil {
		t.Fatal(err)
	}
	if err := prepareLockAsUser(d, path, euid); err == nil {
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

func openDir(t *testing.T, dir string) *os.File {
	t.Helper()
	d, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestLockStaysInTheCheckedDirectoryWhenItIsSwapped(t *testing.T) {
	swaps := map[string]func(t *testing.T, state, victim string){
		"exchange": func(t *testing.T, state, victim string) {
			link := state + ".swap"
			if err := os.Symlink(victim, link); err != nil {
				t.Fatal(err)
			}
			if err := unix.Renameat2(unix.AT_FDCWD, state, unix.AT_FDCWD, link, unix.RENAME_EXCHANGE); err != nil {
				t.Skipf("renameat2: %v", err)
			}
		},
		"rename": func(t *testing.T, state, victim string) {
			if err := os.Rename(state, state+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(victim, state); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, swap := range swaps {
		t.Run(name, func(t *testing.T) {
			saved := lockBeforeOpen
			t.Cleanup(func() { lockBeforeOpen = saved })
			path := filepath.Join(t.TempDir(), ".tm", "state.yml")
			state := filepath.Dir(path)
			if err := os.MkdirAll(state, 0o755); err != nil {
				t.Fatal(err)
			}
			victim := t.TempDir()
			done := false
			lockBeforeOpen = func(string) {
				if !done {
					done = true
					swap(t, state, victim)
				}
			}
			l, err := LockFor(path)
			if err == nil {
				l.Unlock()
			}
			if _, err := os.Lstat(filepath.Join(victim, lockName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("lock file created in the swapped-in directory: %v", err)
			}
		})
	}
}

func TestLockRefusesASymlinkedStateDirectory(t *testing.T) {
	base := t.TempDir()
	victim := t.TempDir()
	if err := os.Symlink(victim, filepath.Join(base, ".tm")); err != nil {
		t.Fatal(err)
	}
	l, err := LockFor(filepath.Join(base, ".tm", "state.yml"))
	if err == nil {
		l.Unlock()
		t.Fatal("a symbolic link to a directory was locked")
	}
	if !strings.Contains(err.Error(), "not a real directory") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(victim, lockName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock file created through the link: %v", err)
	}
}

func TestLockDirectoryIsRootOnlyWhenOthersCannotWrite(t *testing.T) {
	cases := []struct {
		uid  uint32
		perm os.FileMode
		root bool
	}{
		{0, 0o755, true},
		{0, 0o700, true},
		{0, 0o775, false},
		{0, 0o757, false},
		{0, 0o777, false},
		{1000, 0o755, false},
	}
	for _, c := range cases {
		info := dirInfo(c.uid, 0, c.perm)
		if info.root != c.root || info.owner != c.uid {
			t.Errorf("uid %d mode %o: got %+v", c.uid, c.perm, info)
		}
	}
}

func TestLockHandsAForeignFileOverWithoutFollowingLinks(t *testing.T) {
	saved := runLockPrivilege
	t.Cleanup(func() { runLockPrivilege = saved })
	var ran [][]string
	runLockPrivilege = func(name string, args ...string) error {
		ran = append(ran, append([]string{name}, args...))
		return nil
	}
	dir := t.TempDir()
	path := filepath.Join(dir, lockName)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	euid := uint32(os.Geteuid()) + 1
	if err := prepareLockAsUser(openDir(t, dir), path, euid); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 1 || len(ran[0]) != 5 || ran[0][0] != "chown" || ran[0][1] != "-h" || ran[0][2] != "--" || ran[0][4] != path {
		t.Fatalf("ran %v", ran)
	}
}

func TestLockPreparesTheFileInTheOpenedDirectory(t *testing.T) {
	saved := runLockPrivilege
	t.Cleanup(func() { runLockPrivilege = saved })
	var ran []string
	runLockPrivilege = func(name string, args ...string) error {
		ran = append(ran, name)
		return nil
	}
	opened := t.TempDir()
	if err := os.WriteFile(filepath.Join(opened, lockName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), lockName)
	if err := prepareLockAsUser(openDir(t, opened), moved, uint32(os.Geteuid())); err != nil || len(ran) != 0 {
		t.Fatalf("looked up the lock file by path: %v %v", ran, err)
	}
}

func TestLockSameEntry(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	path := filepath.Join(dir, lockName)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if !sameEntry(d, f) {
		t.Fatal("the open lock file was not recognised")
	}
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, path); err != nil {
		t.Fatal(err)
	}
	if sameEntry(d, f) {
		t.Fatal("a replaced lock file was accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if sameEntry(d, f) {
		t.Fatal("a removed lock file was accepted")
	}
	real := filepath.Join(dir, "real")
	if err := os.WriteFile(real, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := os.Open(real)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	if sameEntry(d, g) {
		t.Fatal("a symbolic link to the lock file was accepted")
	}
}

func TestLockOwnerFixesAsRoot(t *testing.T) {
	saved := lockChown
	t.Cleanup(func() { lockChown = saved })
	var calls [][2]int
	lockChown = func(_ *os.File, uid, gid int) error {
		calls = append(calls, [2]int{uid, gid})
		return nil
	}
	cases := []struct {
		name  string
		owner uint32
		dir   lockDirInfo
		want  [][2]int
		fails bool
	}{
		{"foreign file in a root directory goes back to root", 1001, lockDirInfo{owner: 0, root: true}, [][2]int{{0, 0}}, false},
		{"foreign file in a user directory is refused", 1001, lockDirInfo{owner: 1000, gid: 1000}, nil, true},
		{"foreign file in a group-writable root directory goes back to root", 1001, lockDirInfo{owner: 0, gid: 1002}, [][2]int{{0, 0}}, false},
		{"root file is handed to the directory owner", 0, lockDirInfo{owner: 1000, gid: 1001}, [][2]int{{1000, 1001}}, false},
		{"owner file stays", 1000, lockDirInfo{owner: 1000, gid: 1000}, nil, false},
		{"root file in a root directory stays", 0, lockDirInfo{owner: 0, root: true}, nil, false},
	}
	for _, c := range cases {
		calls = nil
		err := fixLockOwner(nil, "tm.lock", c.owner, 0, c.dir)
		if (err != nil) != c.fails {
			t.Errorf("%s: error %v", c.name, err)
		}
		if fmt.Sprint(calls) != fmt.Sprint(c.want) {
			t.Errorf("%s: chown %v, want %v", c.name, calls, c.want)
		}
	}
}

func TestLockOwnerRefusesAForeignFileWhenNotRoot(t *testing.T) {
	saved := lockChown
	t.Cleanup(func() { lockChown = saved })
	lockChown = func(*os.File, int, int) error {
		t.Fatal("chown as a regular user")
		return nil
	}
	for _, dir := range []lockDirInfo{{owner: 0, root: true}, {owner: 0, gid: 1002}, {owner: 1000, gid: 1000}} {
		if err := fixLockOwner(nil, "tm.lock", 1001, 1000, dir); err == nil {
			t.Errorf("%+v: a file of another user was accepted", dir)
		}
	}
}

func TestLockRestoreOwnerIsQuiet(t *testing.T) {
	cmd := lockRestoreCmd("/x/.tm/tm.lock")
	if cmd.Stderr != io.Discard || cmd.Stdout != io.Discard {
		t.Fatal("sudo output is not discarded")
	}
	if want := []string{"sudo", "-n", "chown", "-h", "--", "0:0", "/x/.tm/tm.lock"}; fmt.Sprint(cmd.Args) != fmt.Sprint(want) {
		t.Fatalf("args %v", cmd.Args)
	}
}

func TestLockGivesAHandedOverFileBackToRoot(t *testing.T) {
	savedRun, savedPriv, savedRestore := runLockPrivilege, lockPrivileged, lockRestoreOwner
	t.Cleanup(func() { runLockPrivilege, lockPrivileged, lockRestoreOwner = savedRun, savedPriv, savedRestore })
	if os.Geteuid() == 0 {
		t.Skip("needs a regular user")
	}
	runLockPrivilege = func(name string, args ...string) error {
		for _, d := range []string{"/usr/bin", "/bin"} {
			if _, err := os.Stat(filepath.Join(d, name)); err == nil {
				return exec.Command(filepath.Join(d, name), args...).Run()
			}
		}
		t.Skipf("%s not found", name)
		return nil
	}
	lockPrivileged = func(string) bool { return true }
	var restored []string
	lockRestoreOwner = func(path string) error {
		restored = append(restored, path)
		return nil
	}
	dir := t.TempDir()
	path := filepath.Join(dir, lockName)
	f, handed, err := openLockFile(openDir(t, dir), path, lockDirInfo{root: true})
	if err != nil || !handed {
		t.Fatalf("handed %v err %v", handed, err)
	}
	l := &Lock{f: f, restore: path}
	l.Unlock()
	l.Unlock()
	if len(restored) != 1 || restored[0] != path {
		t.Fatalf("restored %v", restored)
	}
	lockPrivileged = func(string) bool { return false }
	own, err := LockFor(filepath.Join(t.TempDir(), ".tm", "state.yml"))
	if err != nil {
		t.Fatal(err)
	}
	own.Unlock()
	if len(restored) != 1 {
		t.Fatalf("a lock tm did not hand over was changed: %v", restored)
	}
}
