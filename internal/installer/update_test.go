package installer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/state"
)

func savedState(t *testing.T, a *answers.Answers) *state.State {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TM_REGISTRY", filepath.Join(dir, "installs.yml"))
	st := state.New(a, "test", "docker compose")
	st.Path = filepath.Join(dir, "state.yml")
	if a.Mode.IsDocker() {
		st.Path = filepath.Join(a.Dir, ".tm", "state.yml")
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	return st
}

func reload(t *testing.T, st *state.State) *state.State {
	t.Helper()
	data, err := os.ReadFile(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	got := &state.State{Path: st.Path}
	if err := yaml.Unmarshal(data, got); err != nil {
		t.Fatal(err)
	}
	return got
}

func dockerAnswers(t *testing.T) *answers.Answers {
	t.Helper()
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = t.TempDir()
	a.Access.ViaTraefik = false
	a.Access.Port = "5000"
	a.Finalize()
	return a
}

func TestSwitchChannelRecordsWhatTheComposeFileUses(t *testing.T) {
	a := dockerAnswers(t)
	st := savedState(t, a)
	for _, c := range [][2]string{{"beta", "traefik-manager:beta"}, {"stable", "traefik-manager:latest"}} {
		if err := quiet().SwitchChannel(context.Background(), st, c[0]); err != nil {
			t.Fatal(err)
		}
		st = reload(t, st)
		data, err := os.ReadFile(filepath.Join(a.Dir, "docker-compose.yml"))
		if err != nil {
			t.Fatal(err)
		}
		if st.Answers.Channel != c[0] || !strings.Contains(string(data), c[1]) {
			t.Fatalf("recorded %q, want %q in:\n%s", st.Answers.Channel, c[1], data)
		}
	}
}

func TestSwitchChannelRecordsNothingWhenTheComposeFileCannotBeWritten(t *testing.T) {
	a := dockerAnswers(t)
	st := savedState(t, a)
	if err := os.MkdirAll(filepath.Join(a.Dir, "docker-compose.yml", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := quiet().SwitchChannel(context.Background(), st, "beta"); err == nil {
		t.Fatal("expected an error")
	}
	if st.Answers.Channel != "stable" || reload(t, st).Answers.Channel != "stable" {
		t.Fatal("the compose file is still on stable")
	}
}

func TestNativeChannelFollowsTheCheckout(t *testing.T) {
	for fail, want := range map[string]string{"": "beta", "fetch": "stable", "checkout": "stable", "pull": "beta", "pip": "beta"} {
		n, a := newNativeHost(t, "alice", "alice")
		heads := 0
		outputCmd = func(*exec.Cmd) (string, error) { heads++; return strconv.Itoa(heads), nil }
		n.onRun = func(line string) error {
			if fail != "" && strings.Contains(line, fail) {
				return errors.New("stop here")
			}
			return nil
		}
		st := savedState(t, a)
		in := quiet()
		if err := in.SwitchChannel(context.Background(), st, "beta"); err != nil {
			t.Fatal(err)
		}
		if err := in.updateNative(context.Background(), st); (err != nil) != (fail != "") {
			t.Fatalf("%s: err = %v", fail, err)
		}
		if !strings.Contains(strings.Join(n.ran, "\n"), "fetch origin dev") {
			t.Fatalf("%s: ran %v", fail, n.ran)
		}
		if got := reload(t, st); got.Answers.Channel != want || st.Answers.Channel != want {
			t.Errorf("fails at %q: saved %q, in use %q, want %q", fail, got.Answers.Channel, st.Answers.Channel, want)
		}
		if fail != "" {
			continue
		}
		again := quiet()
		st = reload(t, st)
		n.ran = nil
		if err := again.updateNative(context.Background(), st); err != nil || !strings.Contains(strings.Join(n.ran, "\n"), "checkout dev") {
			t.Fatalf("a plain update must stay on dev: %v %v", err, n.ran)
		}
		n.ran = nil
		if err := again.SwitchChannel(context.Background(), st, "stable"); err != nil {
			t.Fatal(err)
		}
		if err := again.updateNative(context.Background(), st); err != nil || !strings.Contains(strings.Join(n.ran, "\n"), "checkout main") {
			t.Fatalf("back to stable: %v %v", err, n.ran)
		}
		if got := reload(t, st).Answers.Channel; got != "stable" {
			t.Fatalf("saved %q", got)
		}
	}
}
