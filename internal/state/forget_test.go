package state

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

func TestForgetDropsOneRegistryEntry(t *testing.T) {
	isolate(t)
	a, b := t.TempDir(), t.TempDir()
	savedInstall(t, answers.ModeFull, a)
	keep := savedInstall(t, answers.ModeTMDocker, b)
	t.Chdir(t.TempDir())
	if err := Forget(filepath.Join(a, ".tm", "state.yml")); err != nil {
		t.Fatal(err)
	}
	st, err := Resolve("")
	if err != nil || st.Path != keep.Path {
		t.Fatalf("expected the remaining install, got %+v %v", st, err)
	}
	if !exists(filepath.Join(a, ".tm", "state.yml")) {
		t.Fatal("forget must leave the state file in place")
	}
	if st, err := Resolve(a); err != nil || st.Dir != a {
		t.Fatalf("a forgotten install stays usable with --dir: %+v %v", st, err)
	}
}

func TestForgetUnknownPathIsRefused(t *testing.T) {
	isolate(t)
	savedInstall(t, answers.ModeFull, t.TempDir())
	if err := Forget(filepath.Join(t.TempDir(), "state.yml")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestForgetSystemStateWithoutRegistry(t *testing.T) {
	unitSandbox(t)
	t.Chdir(t.TempDir())
	agent := savedSystem(t, answers.ModeAgentBinary, nil)
	native := savedSystem(t, answers.ModeTMNative, nil)
	var amb *AmbiguousError
	if _, err := Resolve(""); !errors.As(err, &amb) {
		t.Fatalf("expected two system installs, got %v", err)
	}
	if err := Forget(agent.Path); err != nil {
		t.Fatal(err)
	}
	st, err := Resolve("")
	if err != nil || st.Path != native.Path {
		t.Fatalf("expected the native install, got %+v %v", st, err)
	}
}

func TestResolveDirOfASystemState(t *testing.T) {
	unitSandbox(t)
	t.Chdir(t.TempDir())
	agent := savedSystem(t, answers.ModeAgentBinary, nil)
	savedSystem(t, answers.ModeTMNative, nil)
	st, err := Resolve(filepath.Dir(agent.Path))
	if err != nil || st.Path != agent.Path {
		t.Fatalf("--dir with the agent state directory: %+v %v", st, err)
	}
	if got := (Candidate{Path: agent.Path, Mode: answers.ModeAgentBinary}).Selector(); got != filepath.Dir(agent.Path) {
		t.Fatalf("selector %q", got)
	}
}
