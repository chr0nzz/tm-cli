package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/installer"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := newRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestVersionCommand(t *testing.T) {
	build = Build{Version: "1.2.3", Commit: "abc", Date: "2026-08-22"}
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	_, err := run(t, "version")
	w.Close()
	os.Stdout = old
	var out bytes.Buffer
	out.ReadFrom(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "tm 1.2.3 (abc, 2026-08-22)" {
		t.Fatalf("unexpected version output %q", out.String())
	}
}

func TestInstallRejectsUnknownMode(t *testing.T) {
	_, err := run(t, "install", "--mode", "bogus", "--dry-run")
	if err == nil || !strings.Contains(err.Error(), "unknown mode") {
		t.Fatalf("expected unknown mode error, got %v", err)
	}
}

func TestInstallModeConflictsWithAnswers(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.yml")
	if err := os.WriteFile(p, []byte("mode: agent-binary\nsecrets:\n  TMA_API_KEY: k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, "install", "--mode", "full", "--answers", p, "--dry-run", "--output", dir)
	if err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("expected conflict error, got %v", err)
	}
}

func TestInstallDryRunRendersAnswers(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.yml")
	if err := os.WriteFile(p, []byte("mode: agent-binary\nsecrets:\n  TMA_API_KEY: k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	if _, err := run(t, "install", "--answers", p, "--dry-run", "--output", out, "--dump-answers", filepath.Join(dir, "dump.yml")); err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(filepath.Join(out, "etc/systemd/system/tma.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unit), "EnvironmentFile=/etc/traefik-manager-agent/env") {
		t.Fatalf("unit missing env file:\n%s", unit)
	}
	env, err := os.ReadFile(filepath.Join(out, "etc/traefik-manager-agent/env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(env), "TMA_API_KEY='k'") {
		t.Fatalf("env missing key:\n%s", env)
	}
	dump, err := os.ReadFile(filepath.Join(dir, "dump.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dump), "TMA_API_KEY") || !strings.HasPrefix(string(dump), "mode: agent-binary\n") {
		t.Fatalf("dump wrong:\n%s", dump)
	}
}

func TestPasswordValidation(t *testing.T) {
	cases := map[string]bool{
		"":                       false,
		"short7x":                false,
		"exactly8":               true,
		strings.Repeat("a", 72):  true,
		strings.Repeat("a", 73):  false,
		strings.Repeat("é", 36):  true,
		strings.Repeat("é", 37):  false,
		"a password with spaces": true,
	}
	for pw, ok := range cases {
		err := passwordError(pw)
		if ok && err != nil {
			t.Errorf("%q (%d bytes) should be accepted: %v", pw, len(pw), err)
		}
		if !ok && err == nil {
			t.Errorf("%q (%d bytes) should be rejected", pw, len(pw))
		}
	}
}

func TestReadPasswordStdin(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"correct-horse\n", "correct-horse"},
		{"correct-horse", "correct-horse"},
		{"correct-horse\r\n", "correct-horse"},
		{"correct-horse\nsecond line\n", "correct-horse"},
		{bom + "correct-horse\n", "correct-horse"},
		{"  padded spaces  \n", "  padded spaces  "},
	}
	for _, c := range cases {
		got, err := readPasswordStdin(strings.NewReader(c.in))
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("%q -> %q, want %q", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"", "\n", "short\n"} {
		if _, err := readPasswordStdin(strings.NewReader(bad)); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestPasswordResetFlagConflict(t *testing.T) {
	_, err := run(t, "password", "reset", "--random", "--stdin")
	if err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("expected a flag conflict error, got %v", err)
	}
}

func TestUninstallSelfNeedsYesWhenNonInteractive(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TM_REGISTRY", filepath.Join(dir, "installs.yml"))
	_, err := run(t, "uninstall", "--self")
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected a refusal naming --yes, got %v", err)
	}
}

func TestUninstallWithoutAnInstallMentionsSelf(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TM_REGISTRY", filepath.Join(dir, "installs.yml"))
	t.Setenv("TM_DIR", "")
	_, err := run(t, "uninstall")
	if err == nil || !strings.Contains(err.Error(), "--self") {
		t.Fatalf("the not-found error must point at --self, got %v", err)
	}
}

func TestUpdateRejectsUnknownComponentAndFlagMixes(t *testing.T) {
	cases := map[string][]string{
		"unknown component":  {"update", "nginx"},
		"cannot be combined": {"update", "traefik", "--pin", "v3", "--unpin"},
		"apply to Traefik":   {"update", "crowdsec", "--pin", "v3"},
		"applies to the app": {"update", "traefik", "--channel", "beta"},
	}
	for want, args := range cases {
		_, err := run(t, args...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: expected %q, got %v", args, want, err)
		}
	}
}

func TestUpdateReportsTheAppBeingDown(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TM_REGISTRY", filepath.Join(dir, "installs.yml"))
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = dir
	a.Access.ViaTraefik = false
	a.Access.Port = "1"
	a.Finalize()
	st := state.New(a, "test", "docker compose")
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	orig := updateComponents
	defer func() { updateComponents = orig }()
	for _, want := range []error{nil, installer.ErrAppDown, errors.New("failed")} {
		updateComponents = func(*installer.Installer, context.Context, *state.State, installer.UpdateOptions) error { return want }
		_, err := run(t, "update", "--dir", dir)
		if !errors.Is(err, want) || (err == nil) != (want == nil) {
			t.Errorf("want %v, got %v", want, err)
		}
	}
}

func TestFinishUpdateSavesPrintsTheStatusAndFails(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TM_REGISTRY", filepath.Join(dir, "installs.yml"))
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = dir
	a.Access.ViaTraefik = false
	a.Access.Port = "1"
	a.Channel = answers.ChannelBeta
	a.Finalize()
	for _, want := range []error{nil, installer.ErrAppDown} {
		st := state.New(a, "test", "docker compose")
		var out bytes.Buffer
		u := ui.NewPlain(&out)
		err := finishUpdate(context.Background(), u, installer.New(u, "test"), st, want)
		if !errors.Is(err, want) || (err == nil) != (want == nil) {
			t.Fatalf("want %v, got %v", want, err)
		}
		if !strings.Contains(out.String(), "Health") {
			t.Fatalf("no status:\n%s", out.String())
		}
		got, err := state.Load(st.Path)
		if err != nil || got.Answers.Channel != answers.ChannelBeta {
			t.Fatalf("state not saved: %v %+v", err, got)
		}
		if err := os.Remove(st.Path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChangingCommandsWaitForTheLock(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TM_REGISTRY", filepath.Join(dir, "installs.yml"))
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = dir
	a.Access.ViaTraefik = false
	a.Access.Port = "1"
	a.Finalize()
	st := state.New(a, "test", "docker compose")
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	orig := updateComponents
	defer func() { updateComponents = orig }()
	ran := false
	updateComponents = func(*installer.Installer, context.Context, *state.State, installer.UpdateOptions) error {
		ran = true
		return nil
	}
	held, err := state.LockFor(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"update"}, {"update", "--adopt", "--check"}, {"uninstall", "--yes"}} {
		_, err := run(t, append(args, "--dir", dir)...)
		if !errors.Is(err, state.ErrLocked) {
			t.Errorf("%v: want the lock error, got %v", args, err)
		}
	}
	if ran {
		t.Fatal("update ran while another run held the lock")
	}
	if _, err := os.Stat(st.Path); err != nil {
		t.Fatalf("uninstall removed the state while locked: %v", err)
	}
	held.Unlock()
	if _, err := run(t, "update", "--dir", dir); err != nil || !ran {
		t.Fatalf("update after the lock was released: ran %v, %v", ran, err)
	}
}

func TestSelfUpdateNeverMovesBackwards(t *testing.T) {
	orig := latestTM
	defer func() { latestTM = orig }()
	latestTM = func(context.Context, string) (string, error) { return "v1.16.2", nil }
	cases := []struct {
		current, requested string
		force              bool
		target, fails      string
	}{
		{"1.16.1", "", false, "v1.16.2", ""},
		{"1.16.2", "", false, "", ""},
		{"1.17.0", "", false, "", ""},
		{"1.16.10", "", false, "", ""},
		{"1.16.2-4-gabc1234", "", false, "", ""},
		{"1.16.2-4-gabc1234-dirty", "", false, "", ""},
		{"1.16.1-4-gabc1234", "", false, "v1.16.2", ""},
		{"dev", "", false, "", "development build"},
		{"abc1234", "", false, "", "development build"},
		{"dev", "", true, "v1.16.2", ""},
		{"1.16.2", "1.16.0", false, "", "not newer"},
		{"1.16.2", "v1.16.0", true, "v1.16.0", ""},
		{"1.16.0", "1.16.1", false, "v1.16.1", ""},
		{"1.16.0", "../x", false, "", "not a release version"},
	}
	for _, c := range cases {
		p, err := planSelfUpdate(context.Background(), c.current, c.requested, c.force)
		if c.fails != "" {
			if err == nil || !strings.Contains(err.Error(), c.fails) {
				t.Errorf("%s -> %q: want %q, got %+v %v", c.current, c.requested, c.fails, p, err)
			}
			continue
		}
		if err != nil || p.Target != c.target {
			t.Errorf("%s -> %q force %v: got %q %v, want %q", c.current, c.requested, c.force, p.Target, err, c.target)
		}
	}
}

func TestInterruptedUpdateSavesAndExits130(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TM_REGISTRY", filepath.Join(dir, "installs.yml"))
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = dir
	a.Access.ViaTraefik = false
	a.Access.Port = "1"
	a.Finalize()
	st := state.New(a, "test", "docker compose")
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	orig := updateComponents
	defer func() { updateComponents = orig }()
	updateComponents = func(_ *installer.Installer, _ context.Context, st *state.State, _ installer.UpdateOptions) error {
		st.TraefikVersion = "v3.9.1"
		return fmt.Errorf("waiting: %w", context.Canceled)
	}
	_, err := run(t, "update", "--dir", dir)
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 130 {
		t.Fatalf("want exit 130, got %v", err)
	}
	got, err := state.Load(st.Path)
	if err != nil || got.TraefikVersion != "v3.9.1" {
		t.Fatalf("state not saved: %v %+v", err, got)
	}
}

func TestControlTakesOneTargetAndNoAppOnlyFlag(t *testing.T) {
	for _, action := range []string{"restart", "start", "stop"} {
		if _, err := run(t, action, "--app-only"); err == nil || !strings.Contains(err.Error(), "unknown flag") {
			t.Fatalf("%s accepted --app-only: %v", action, err)
		}
		if _, err := run(t, action, "traefik", "crowdsec"); err == nil || !strings.Contains(err.Error(), "at most 1 arg") {
			t.Fatalf("%s accepted two targets: %v", action, err)
		}
	}
}

func lockTestInstall(t *testing.T) (string, *answers.Answers) {
	t.Helper()
	bin, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TM_REGISTRY", filepath.Join(dir, "installs.yml"))
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = filepath.Join(dir, "stack")
	a.Access.ViaTraefik = false
	a.Access.Port = "1"
	a.Finalize()
	return dir, a
}

func TestInstallWaitsForTheLock(t *testing.T) {
	dir, a := lockTestInstall(t)
	p := filepath.Join(dir, "a.yml")
	if err := dumpAnswers(a, p); err != nil {
		t.Fatal(err)
	}
	held, err := state.LockFor(state.PathFor(a))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Unlock()
	if _, err := run(t, "install", "--answers", p, "--yes"); !errors.Is(err, state.ErrLocked) {
		t.Fatalf("want the lock error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(a.Dir, "docker-compose.yml")); err == nil {
		t.Fatal("install wrote files while another run held the lock")
	}
}

func TestReconfigureAndAddWaitForTheLock(t *testing.T) {
	_, a := lockTestInstall(t)
	st := state.New(a, "test", "docker compose")
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	held, err := state.LockFor(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Unlock()
	for _, args := range [][]string{{"reconfigure"}, {"add", "crowdsec"}} {
		if _, err := run(t, append(args, "--dir", a.Dir)...); !errors.Is(err, state.ErrLocked) {
			t.Errorf("%v: want the lock error, got %v", args, err)
		}
	}
}
