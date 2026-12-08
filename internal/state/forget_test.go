package state

import (
	"errors"
	"os"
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

func TestSelectorOfUnreadableDockerState(t *testing.T) {
	c := Candidate{Path: filepath.Join("/srv", "stack", ".tm", "state.yml"), Err: errors.New("bad")}
	if got := c.Selector(); got != filepath.Join("/srv", "stack") {
		t.Fatalf("selector %q", got)
	}
}

func TestForgetDirOfSystemState(t *testing.T) {
	unitSandbox(t)
	t.Chdir(t.TempDir())
	agent := savedSystem(t, answers.ModeAgentBinary, nil)
	native := savedSystem(t, answers.ModeTMNative, nil)
	gone, err := ForgetDir(filepath.Dir(agent.Path))
	if err != nil || len(gone) != 1 || gone[0] != agent.Path {
		t.Fatalf("forget the agent state directory: %v %v", gone, err)
	}
	st, err := Resolve("")
	if err != nil || st.Path != native.Path {
		t.Fatalf("expected the native install, got %+v %v", st, err)
	}
	if _, err := ForgetDir(t.TempDir()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestForgetAllSystemStatesStaysForgotten(t *testing.T) {
	unitSandbox(t)
	t.Chdir(t.TempDir())
	agent := savedSystem(t, answers.ModeAgentBinary, nil)
	native := savedSystem(t, answers.ModeTMNative, nil)
	if err := Forget(agent.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := ForgetDir(filepath.Dir(native.Path)); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("forgotten system installs must not come back, got %v", err)
	}
	if st, err := Resolve(filepath.Dir(agent.Path)); err != nil || st.Path != agent.Path {
		t.Fatalf("a forgotten system install stays usable with --dir: %+v %v", st, err)
	}
}

func TestForgettingTheLastUserInstallDoesNotPickAnUnlistedSystemInstall(t *testing.T) {
	unitSandbox(t)
	t.Chdir(t.TempDir())
	agent := savedSystem(t, answers.ModeAgentBinary, nil)
	if err := Forget(agent.Path); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	user := savedInstall(t, answers.ModeTMDocker, dir)
	if err := Forget(user.Path); err != nil {
		t.Fatal(err)
	}
	if st, err := Resolve(""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected nothing, got %+v %v", st, err)
	}
}

func TestSavingAForgottenSystemInstallListsItAgain(t *testing.T) {
	unitSandbox(t)
	t.Chdir(t.TempDir())
	agent := savedSystem(t, answers.ModeAgentBinary, nil)
	if err := Forget(agent.Path); err != nil {
		t.Fatal(err)
	}
	st, err := Load(agent.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if st, err := Resolve(""); err != nil || st.Path != agent.Path {
		t.Fatalf("saved install must be listed again: %+v %v", st, err)
	}
	if err := Unregister(agent.Path); err != nil {
		t.Fatal(err)
	}
	if st, err := Resolve(""); err != nil || st.Path != agent.Path {
		t.Fatalf("saving must clear the forgotten mark: %+v %v", st, err)
	}
}

func TestResolveDirOfAnUntrustedSystemStateIsRefused(t *testing.T) {
	unitSandbox(t)
	t.Chdir(t.TempDir())
	agent := savedSystem(t, answers.ModeAgentBinary, nil)
	savedSystem(t, answers.ModeTMNative, nil)
	chmodPath(t, agent.Path, 0o666)
	if _, err := Resolve(filepath.Dir(agent.Path)); err == nil {
		t.Fatal("a state file others can write must be refused through --dir")
	}
	link := filepath.Join(t.TempDir(), "agent")
	if err := os.Symlink(filepath.Dir(agent.Path), link); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(link); err == nil {
		t.Fatal("a state file others can write must be refused through a linked --dir")
	}
}

func TestForgottenSystemInstallIsNotAdoptedFromItsUnit(t *testing.T) {
	for _, tc := range []struct {
		mode answers.Mode
		unit string
		path *string
	}{
		{answers.ModeAgentBinary, "tma.service", &agentUnitPath},
		{answers.ModeTMNative, "traefik-manager.service", &nativeUnitPath},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			unitSandbox(t)
			installUnit(t, tc.unit, *tc.path)
			t.Chdir(t.TempDir())
			st := savedSystem(t, tc.mode, nil)
			if err := Forget(st.Path); err != nil {
				t.Fatal(err)
			}
			if got, err := Resolve(""); !errors.Is(err, ErrNotFound) {
				t.Fatalf("forgotten install came back through its unit: %+v %v", got, err)
			}
			if got, err := Resolve(filepath.Dir(st.Path)); err != nil || got.Path != st.Path {
				t.Fatalf("still usable with --dir: %+v %v", got, err)
			}
		})
	}
}
