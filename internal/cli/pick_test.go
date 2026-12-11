package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/huh/v2"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

func twoInstalls(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("TM_REGISTRY", filepath.Join(t.TempDir(), "installs.yml"))
	t.Setenv("TM_DIR", "")
	var dirs []string
	for _, m := range []answers.Mode{answers.ModeFull, answers.ModeTMDocker} {
		d := t.TempDir()
		a := answers.Defaults(m)
		a.Dir = d
		a.Domain = "example.com"
		a.TLS.Email = "me@example.com"
		a.Finalize()
		if err := state.New(a, "1.16.0", "docker compose").Save(); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, d)
	}
	t.Chdir(t.TempDir())
	return dirs[0], dirs[1]
}

func ambiguous(t *testing.T) *state.AmbiguousError {
	t.Helper()
	_, err := state.Resolve("")
	amb, ok := err.(*state.AmbiguousError)
	if !ok {
		t.Fatalf("expected ambiguity, got %v", err)
	}
	return amb
}

func stubChoices(t *testing.T, choices ...int) {
	t.Helper()
	orig := chooseInstall
	t.Cleanup(func() { chooseInstall = orig })
	chooseInstall = func(_ context.Context, _ string, opts []huh.Option[int]) (int, error) {
		if len(choices) == 0 {
			t.Fatal("unexpected question")
		}
		c := choices[0]
		choices = choices[1:]
		return c, nil
	}
}

func TestPickInstallUsesTheChosenOne(t *testing.T) {
	_, b := twoInstalls(t)
	stubChoices(t, 1)
	var out bytes.Buffer
	st, err := pickInstall(context.Background(), ui.NewPlain(&out), ambiguous(t))
	if err != nil || st == nil || st.Dir != b {
		t.Fatalf("picked %+v err=%v", st, err)
	}
	if !strings.Contains(out.String(), "--dir "+b) {
		t.Fatalf("expected a --dir hint, got %q", out.String())
	}
}

func TestPickInstallForgetsOneAfterConfirm(t *testing.T) {
	a, b := twoInstalls(t)
	stubChoices(t, choiceForget, 0)
	orig := confirmForget
	t.Cleanup(func() { confirmForget = orig })
	asked := false
	confirmForget = func(string, bool) (bool, error) { asked = true; return true, nil }
	var out bytes.Buffer
	st, err := pickInstall(context.Background(), ui.NewPlain(&out), ambiguous(t))
	var ee *exitError
	if st != nil || !errors.As(err, &ee) || ee.code != 0 || !asked {
		t.Fatalf("forgetting must stop the command instead of using what is left: st=%+v asked=%v err=%v", st, asked, err)
	}
	st, err = state.Resolve("")
	if err != nil || st.Dir != b {
		t.Fatalf("expected only %s to be left, got %+v %v", b, st, err)
	}
	if st, err := state.Resolve(a); err != nil || st.Dir != a {
		t.Fatalf("forgotten install must stay usable with --dir: %v", err)
	}
}

func TestPickInstallKeepsBothWhenNotConfirmed(t *testing.T) {
	twoInstalls(t)
	stubChoices(t, choiceForget, 0)
	orig := confirmForget
	t.Cleanup(func() { confirmForget = orig })
	confirmForget = func(string, bool) (bool, error) { return false, nil }
	var out bytes.Buffer
	if _, err := pickInstall(context.Background(), ui.NewPlain(&out), ambiguous(t)); err == nil {
		t.Fatal("a refused confirm must stop")
	}
	if amb := ambiguous(t); len(amb.Candidates) != 2 {
		t.Fatalf("both installs must stay listed: %+v", amb.Candidates)
	}
}

func TestForgetCommand(t *testing.T) {
	a, b := twoInstalls(t)
	if _, err := run(t, "forget"); err == nil || !strings.Contains(err.Error(), "--dir") {
		t.Fatalf("forget without a target: %v", err)
	}
	if _, err := run(t, "forget", "--dir", a); err != nil {
		t.Fatal(err)
	}
	st, err := state.Resolve("")
	if err != nil || st.Dir != b {
		t.Fatalf("expected only %s left, got %+v %v", b, st, err)
	}
	if _, err := run(t, "forget", t.TempDir()); err == nil {
		t.Fatal("forgetting a directory without an install must fail")
	}
}

func TestStatusWithSeveralInstallsSuggestsForget(t *testing.T) {
	twoInstalls(t)
	r, w := pipeStdout(t)
	_, err := run(t, "status")
	w.Close()
	out := r()
	if err == nil {
		t.Fatal("expected an error without a terminal")
	}
	if !strings.Contains(out, "tm forget --dir") {
		t.Fatalf("expected a tm forget hint, got %q", out)
	}
}

func pipeStdout(t *testing.T) (func() string, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = old })
	return func() string {
		os.Stdout = old
		var b bytes.Buffer
		b.ReadFrom(r)
		return b.String()
	}, w
}

func TestForgetCommandUnreadableInstall(t *testing.T) {
	a, b := twoInstalls(t)
	if err := os.WriteFile(filepath.Join(a, ".tm", "state.yml"), []byte("version: 99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if amb := ambiguous(t); amb.Candidates[0].Err == nil {
		t.Fatalf("expected an unreadable candidate: %+v", amb.Candidates)
	}
	if _, err := run(t, "forget", "--dir", a); err != nil {
		t.Fatalf("an unreadable install must be forgettable: %v", err)
	}
	st, err := state.Resolve("")
	if err != nil || st.Dir != b {
		t.Fatalf("expected only %s left, got %+v %v", b, st, err)
	}
}

func TestForgetCommandThroughSymlink(t *testing.T) {
	a, b := twoInstalls(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(a, link); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "forget", link); err != nil {
		t.Fatalf("forget through a symbolic link: %v", err)
	}
	st, err := state.Resolve("")
	if err != nil || st.Dir != b {
		t.Fatalf("expected only %s left, got %+v %v", b, st, err)
	}
}
