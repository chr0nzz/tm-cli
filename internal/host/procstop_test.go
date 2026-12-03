package host

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func fakeProc(t *testing.T, procs map[int][2]int) {
	t.Helper()
	dir := t.TempDir()
	for pid, p := range procs {
		d := filepath.Join(dir, strconv.Itoa(pid))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		stat := strconv.Itoa(pid) + " (some (odd) name) S " + strconv.Itoa(p[0]) + " " + strconv.Itoa(p[1]) + " " + strconv.Itoa(p[1]) + " 0 -1\n"
		if err := os.WriteFile(filepath.Join(d, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	saved := procDir
	procDir = dir
	t.Cleanup(func() { procDir = saved })
}

func TestCancellingASudoBuildStopsWhatItStarted(t *testing.T) {
	sleeper := exec.Command("sleep", "30")
	if err := sleeper.Start(); err != nil {
		t.Skip("no sleep: ", err)
	}
	defer sleeper.Wait()
	root := sleeper.Process.Pid
	fakeProc(t, map[int][2]int{
		root:   {1, 1},
		900001: {root, 1},
		900002: {900001, 900002},
		900003: {900002, 900002},
		900004: {1, 1},
	})
	var gotUser string
	var got []string
	saved := signalAs
	signalAs = func(user string, targets []string) error {
		gotUser, got = user, targets
		return nil
	}
	t.Cleanup(func() { signalAs = saved })

	withAccounts(t, 1000, rootAccount, aliceAccount, Account{Name: "traefik-manager", UID: 990, GID: 990})
	orig := lookPath
	lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	defer func() { lookPath = orig }()
	cmd := RunAs(context.Background(), "traefik-manager", "git", "pull")
	if cmd.Cancel == nil {
		t.Fatal("a sudo build needs a cancel that stops the build, not only sudo")
	}
	cmd.Process = sleeper.Process
	if err := cmd.Cancel(); err != nil {
		t.Fatal(err)
	}
	if gotUser != "traefik-manager" || strings.Join(got, " ") != "-900002 900001 900002 900003" {
		t.Fatalf("signalled %q as %s", got, gotUser)
	}
	var exit *exec.ExitError
	if err := sleeper.Wait(); !errors.As(err, &exit) {
		t.Fatalf("sudo itself must get SIGTERM, wait = %v", err)
	}
}
