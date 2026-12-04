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
	uids := map[int]int{}
	for pid := range procs {
		uids[pid] = 990
	}
	fakeProcUIDs(t, procs, uids)
}

func fakeProcUIDs(t *testing.T, procs map[int][2]int, uids map[int]int) {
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
		status := "Name:\tx\nUid:\t" + strconv.Itoa(uids[pid]) + "\t" + strconv.Itoa(uids[pid]) + "\t0\t0\n"
		if err := os.WriteFile(filepath.Join(d, "status"), []byte(status), 0o644); err != nil {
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

func TestCancellingASudoBuildOnlySignalsTheBuildUser(t *testing.T) {
	withAccounts(t, 1000, rootAccount, aliceAccount, Account{Name: "traefik-manager", UID: 990, GID: 990})
	fakeProcUIDs(t, map[int][2]int{
		900000: {1, 1},
		900001: {900000, 900001},
		900002: {900001, 900001},
		900003: {900000, 900003},
		900004: {900003, 900003},
	}, map[int]int{900000: 0, 900001: 990, 900002: 0, 900003: 0, 900004: 990})
	var got []string
	saved := signalAs
	signalAs = func(user string, targets []string) error {
		got = targets
		return nil
	}
	t.Cleanup(func() { signalAs = saved })
	_ = stopBuild(900000, "traefik-manager")
	if strings.Join(got, " ") != "-900001 900001 900004" {
		t.Fatalf("signalled %q", got)
	}
	got = nil
	_ = stopBuild(900000, "nobody-here")
	if got != nil {
		t.Fatalf("an unknown user signalled %q", got)
	}
}

func TestSignalAsNeverFallsBackToRoot(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte("#!/bin/sh\necho \"$*\" >> "+log+"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := signalAs("traefik-manager", []string{"900001"}); err == nil {
		t.Fatal("a failed kill reported success")
	}
	data, _ := os.ReadFile(log)
	if got := strings.TrimSpace(string(data)); got != "-n -u traefik-manager kill -TERM -- 900001" {
		t.Fatalf("sudo ran %q", got)
	}
}
