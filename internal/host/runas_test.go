package host

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const showStreams = `s=$(readlink /proc/$$/fd/0 /proc/$$/fd/1 /proc/$$/fd/2); echo "$s" > "$1"; echo out; echo err >&2`

func captureStreams(t *testing.T) func() string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "terminal"))
	if err != nil {
		t.Fatal(err)
	}
	in, out, errOut := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = f, f, f
	t.Cleanup(func() {
		os.Stdin, os.Stdout, os.Stderr = in, out, errOut
		f.Close()
	})
	return func() string {
		data, _ := os.ReadFile(f.Name())
		return string(data)
	}
}

func checkStreams(t *testing.T, user string) {
	t.Helper()
	got := filepath.Join(t.TempDir(), "streams")
	terminal := captureStreams(t)
	if err := Run(RunAs(context.Background(), user, "sh", "-c", showStreams, "sh", got)); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(got)
	lines := strings.Fields(string(data))
	if len(lines) != 3 || lines[0] != "/dev/null" || !strings.HasPrefix(lines[1], "pipe:") || !strings.HasPrefix(lines[2], "pipe:") {
		t.Fatalf("streams = %v", lines)
	}
	if out := terminal(); !strings.Contains(out, "out\n") || !strings.Contains(out, "err\n") {
		t.Fatalf("output was lost: %q", out)
	}
}

func TestRunAsGivesTheCommandPipes(t *testing.T) {
	checkStreams(t, CurrentUser())
}

func TestRunAsThroughSudoGivesTheCommandPipes(t *testing.T) {
	withAccounts(t, 1000, aliceAccount, Account{Name: "bob", UID: 1001, GID: 1001})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte("#!/bin/sh\nshift 2\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	checkStreams(t, "bob")
}

func TestRunAsDoesNotWaitForBackgroundChildren(t *testing.T) {
	orig := pipeWait
	pipeWait = 100 * time.Millisecond
	defer func() { pipeWait = orig }()
	start := time.Now()
	pids := filepath.Join(t.TempDir(), "pids")
	defer func() {
		data, _ := os.ReadFile(pids)
		exec.Command("kill", strings.Fields(string(data))...).Run()
	}()
	command := func(script string) *exec.Cmd {
		return RunAs(context.Background(), CurrentUser(), "sh", "-c", strings.Replace(script, "&", "& echo $! >> "+pids+";", 1))
	}
	if err := Run(command("sleep 20 & exit 0")); err != nil {
		t.Errorf("Run: %v", err)
	}
	if out, err := Output(command("echo head; sleep 20 & exit 0")); err != nil || out != "head" {
		t.Errorf("Output = %q, %v", out, err)
	}
	if err := Run(command("sleep 20 & exit 3")); err == nil {
		t.Error("a failed command must stay an error")
	}
	if out, err := Output(command("echo head; sleep 20 & exit 3")); err == nil || out != "head" {
		t.Errorf("Output = %q, %v", out, err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
}
