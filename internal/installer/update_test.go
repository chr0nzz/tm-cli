package installer

import (
	"bytes"
	"context"
	"errors"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/ui"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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

func TestSwitchChannelFollowsTheComposeFile(t *testing.T) {
	a := dockerAnswers(t)
	st := savedState(t, a)
	file := filepath.Join(a.Dir, "docker-compose.yml")
	for _, c := range [][3]string{
		{"ghcr.io/chr0nzz/traefik-manager:beta", "stable", "traefik-manager:latest"},
		{"ghcr.io/chr0nzz/traefik-manager:latest", "beta", "traefik-manager:beta"},
		{"ghcr.io/chr0nzz/traefik-manager:v1.15.9", "stable", "traefik-manager:v1.15.9"},
	} {
		image, channel, want := c[0], c[1], c[2]
		st.Answers.Channel = channel
		body := []byte("services:\n  traefik-manager:\n    image: " + image + "\n")
		if err := os.WriteFile(file, body, 0o644); err != nil {
			t.Fatal(err)
		}
		st.Own("docker-compose.yml", body)
		if err := quiet().SwitchChannel(context.Background(), st, channel); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(file)
		if err != nil || !strings.Contains(string(data), want) {
			t.Errorf("%s: want %s in:\n%s", image, want, data)
		}
	}
}

func TestSwitchChannelKeepsAHandEditedComposeFile(t *testing.T) {
	for _, adopted := range []bool{false, true} {
		a := dockerAnswers(t)
		st := savedState(t, a)
		file := filepath.Join(a.Dir, "docker-compose.yml")
		written := "services:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n"
		edited := "services:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:beta\n    volumes:\n      - /srv/mine:/data\n  mine:\n    image: alpine\n"
		st.Own("docker-compose.yml", []byte(written))
		st.Adopted = adopted
		body := edited
		if adopted {
			body = written
		}
		if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, channel := range []string{"stable", "beta"} {
			err := quiet().SwitchChannel(context.Background(), st, channel)
			if adopted && channel == "stable" {
				if err != nil {
					t.Errorf("nothing to switch: %v", err)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), "tm reconfigure") {
				t.Errorf("adopted=%v %s: want a refusal, got %v", adopted, channel, err)
			}
			if data, _ := os.ReadFile(file); string(data) != body {
				t.Fatalf("adopted=%v %s: the file changed:\n%s", adopted, channel, data)
			}
		}
	}
}

func TestNativeUpdateFinishesAFailedBuild(t *testing.T) {
	for _, fail := range []string{"checkout", "git -C", "pip", "setup-assets", "restart"} {
		n, a := newNativeHost(t, "alice", "alice")
		heads := 0
		outputCmd = func(*exec.Cmd) (string, error) { heads++; return strconv.Itoa(heads), nil }
		calls := 0
		n.onRun = func(line string) error {
			if !strings.Contains(line, fail) {
				return nil
			}
			if calls++; fail == "git -C" && calls < 3 {
				return nil
			}
			return errors.New("stop here")
		}
		st := savedState(t, a)
		step := map[string]string{"checkout": "git checkout", "git -C": "git pull", "pip": "install python dependencies", "setup-assets": "build assets", "restart": "stop here"}[fail]
		if _, err := quiet().updateNative(context.Background(), st); err == nil || !strings.Contains(err.Error(), step) {
			t.Fatalf("%s: want an error naming %q, got %v", fail, step, err)
		}
		st = reload(t, st)
		n.ran, n.onRun = nil, nil
		outputCmd = func(*exec.Cmd) (string, error) { return "same", nil }
		if updated, err := quiet().updateNative(context.Background(), st); err != nil || !updated || !strings.Contains(strings.Join(n.ran, "\n"), "pip install") {
			t.Fatalf("%s: the build must run again: %v %v %v", fail, updated, err, n.ran)
		}
		st = reload(t, st)
		if updated, err := quiet().updateNative(context.Background(), st); err != nil || updated || reload(t, st).BuildPending {
			t.Fatalf("%s: nothing is left to build: %v %v", fail, updated, err)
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
		if _, err := in.updateNative(context.Background(), st); (err != nil) != (fail != "") {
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
		if _, err := again.updateNative(context.Background(), st); err != nil || !strings.Contains(strings.Join(n.ran, "\n"), "checkout dev") {
			t.Fatalf("a plain update must stay on dev: %v %v", err, n.ran)
		}
		n.ran = nil
		if err := again.SwitchChannel(context.Background(), st, "stable"); err != nil {
			t.Fatal(err)
		}
		if _, err := again.updateNative(context.Background(), st); err != nil || !strings.Contains(strings.Join(n.ran, "\n"), "checkout main") {
			t.Fatalf("back to stable: %v %v", err, n.ran)
		}
		if got := reload(t, st).Answers.Channel; got != "stable" {
			t.Fatalf("saved %q", got)
		}
	}
}

func quickUpdates(t *testing.T) {
	t.Helper()
	timeout, settle, poll := updateTimeout, updateSettle, updatePoll
	t.Cleanup(func() { updateTimeout, updateSettle, updatePoll = timeout, settle, poll })
	updateTimeout, updateSettle, updatePoll = 400*time.Millisecond, 150*time.Millisecond, 10*time.Millisecond
}

func appPort(t *testing.T, code int) string {
	t.Helper()
	if code == 0 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		_, port, _ := net.SplitHostPort(l.Addr().String())
		return port
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

func TestCheckUpdated(t *testing.T) {
	cases := []struct {
		name     string
		code     int
		answered bool
		unit     string
		flap     bool
		want     string
	}{
		{"healthy", 200, true, "active", false, ""},
		{"healthy while the unit state is unknown", 200, true, "", false, ""},
		{"stopped answering", 0, true, "active", false, "does not answer"},
		{"errors after it answered", 500, true, "active", false, "does not answer"},
		{"unknown state and stopped answering", 0, true, "", false, "does not answer"},
		{"no health endpoint in the older version", 404, true, "active", false, ""},
		{"never reachable and running", 0, false, "active", false, ""},
		{"never reachable and reloading", 0, false, "reloading", false, ""},
		{"never reachable and unknown", 0, false, "", false, ""},
		{"failed", 0, false, "failed", false, "not running"},
		{"waiting for a restart", 0, false, "activating", false, "not running"},
		{"restart loop seen as active", 0, false, "active", true, "keeps restarting"},
		{"restart loop behind another program on the port", 404, true, "active", true, "keeps restarting"},
	}
	for _, mode := range []answers.Mode{answers.ModeTMNative, answers.ModeFullNative, answers.ModeAgentBinary} {
		for _, c := range cases {
			t.Run(string(mode)+" "+c.name, func(t *testing.T) {
				f := newFakeHost(t)
				quickUpdates(t)
				unit, restarts := nativeUnit, 3
				if mode == answers.ModeAgentBinary {
					unit = agentUnit
				}
				f.outputs = func(line string) (string, error) {
					if line != "systemctl show -p ActiveState -p NRestarts "+unit || c.unit == "" {
						return "", errors.New("unknown")
					}
					if c.flap {
						restarts++
					}
					return "NRestarts=" + strconv.Itoa(restarts) + "\nActiveState=" + c.unit, nil
				}
				a := answers.Defaults(mode)
				a.Native.Port = appPort(t, c.code)
				a.Agent.Port = a.Native.Port
				err := quiet().checkUpdated(context.Background(), state.New(a, "test", ""), c.answered, "")
				if c.want == "" && err != nil || c.want != "" && (!errors.Is(err, ErrAppDown) || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "tm logs")) {
					t.Fatalf("want %q, got %v", c.want, err)
				}
			})
		}
	}
}

func TestCheckUpdatedStopsOnInterrupt(t *testing.T) {
	newFakeHost(t)
	quickUpdates(t)
	a := answers.Defaults(answers.ModeTMNative)
	a.Native.Port = appPort(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := quiet().checkUpdated(ctx, state.New(a, "test", ""), true, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("an interrupted wait must return the interruption, got %v", err)
	}
}

func TestUpdateNativeReportsWhetherItRestarted(t *testing.T) {
	_, a := newNativeHost(t, "alice", "alice")
	outputCmd = func(*exec.Cmd) (string, error) { return "same", nil }
	if updated, err := quiet().updateNative(context.Background(), savedState(t, a)); err != nil || updated {
		t.Fatalf("nothing changed: %v %v", updated, err)
	}
	in := quiet()
	in.Force = true
	if updated, err := in.updateNative(context.Background(), savedState(t, a)); err != nil || !updated {
		t.Fatalf("forced: %v %v", updated, err)
	}
}

func fakeDocker(t *testing.T, recreate bool, status, count string) {
	t.Helper()
	bin := t.TempDir()
	after := "old"
	if recreate {
		after = "new"
	}
	script := `#!/bin/sh
case "$*" in
*" ps -a -q traefik-manager"*) echo "a warning" >&2; if [ -f ` + bin + `/up ]; then echo ` + after + `; else echo old; fi ;;
*" up -d"*) touch ` + bin + `/up ;;
"inspect --format {{.State.Status}} {{.RestartCount}} ` + after + `") echo x >> ` + bin + `/n; echo "` + status + ` ` + count + `" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestDockerUpdateFailsOnlyWhenTheNewContainerIsDown(t *testing.T) {
	cases := []struct {
		name          string
		component     string
		traefik       bool
		recreate      bool
		status, count string
		code          int
		want          string
	}{
		{"healthy", ComponentAll, false, true, "running", "0", 200, ""},
		{"restarting", ComponentAll, false, true, "restarting", "4", 0, "keeps restarting"},
		{"exited", ComponentApp, false, true, "exited", "0", 0, "not running"},
		{"counting restarts while running", ComponentAll, false, true, "running", "$(wc -l < ${0%/*}/n | tr -d ' ')", 0, "keeps restarting"},
		{"running but never reachable", ComponentAll, false, true, "running", "0", 0, ""},
		{"running behind traefik on a domain that does not answer", ComponentAll, true, true, "running", "0", 0, ""},
		{"restarting behind traefik", ComponentAll, true, true, "restarting", "4", 0, "keeps restarting"},
		{"nothing changed", ComponentAll, false, false, "restarting", "4", 0, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			quickUpdates(t)
			fakeDocker(t, c.recreate, c.status, c.count)
			a := dockerAnswers(t)
			a.Access.Port = appPort(t, c.code)
			a.Access.ViaTraefik = c.traefik
			a.Hosts.Manager = "manager.invalid"
			compose := "services:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n"
			if err := os.WriteFile(filepath.Join(a.Dir, "docker-compose.yml"), []byte(compose), 0o644); err != nil {
				t.Fatal(err)
			}
			in := quiet()
			in.Compose = []string{"docker", "compose"}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			err := in.UpdateComponents(ctx, savedState(t, a), UpdateOptions{Component: c.component})
			if c.want == "" && err != nil || c.want != "" && (!errors.Is(err, ErrAppDown) || !strings.Contains(err.Error(), c.want)) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
}

func TestOwnPortIsFalseBehindTraefik(t *testing.T) {
	for _, mode := range answers.Modes {
		for _, via := range []bool{true, false} {
			a := answers.Defaults(mode)
			a.Access.ViaTraefik = via
			want := mode != answers.ModeFull && (mode != answers.ModeTMDocker || !via)
			if got := ownPort(state.New(a, "test", "")); got != want {
				t.Errorf("%s via traefik %v: %v", mode, via, got)
			}
		}
	}
}

func TestNativeUpdateFailsWhenTheAppStopsAnswering(t *testing.T) {
	for _, changed := range []bool{true, false} {
		quickUpdates(t)
		n, a := newNativeHost(t, "alice", "alice")
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer srv.Close()
		u, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		a.Native.Port = u.Port()
		heads := 0
		outputCmd = func(*exec.Cmd) (string, error) {
			if changed {
				heads++
			}
			return strconv.Itoa(heads), nil
		}
		n.onRun = func(line string) error {
			if strings.Contains(line, " pull") && !changed || strings.Contains(line, "restart") {
				srv.Close()
			}
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err = quiet().UpdateComponents(ctx, savedState(t, a), UpdateOptions{Component: ComponentApp})
		if errors.Is(err, ErrAppDown) != changed || !changed && err != nil {
			t.Fatalf("changed %v: %v", changed, err)
		}
	}
}

func fakeTraefikDocker(t *testing.T, label string) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
*" ps -a -q traefik") [ "` + label + `" = psfail ] && exit 1; echo c1 ;;
"inspect --format "*" c1") echo "` + label + `" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestDockerTraefikKeepsItsMajorVersion(t *testing.T) {
	cases := []struct {
		name, image, label, latest string
		major                      bool
		component                  string
		pulled                     string
	}{
		{"new major held", "traefik:latest", "v3.8.0", "v4.0.0", false, ComponentTraefik, ""},
		{"new major held in all", "traefik:latest", "v3.8.0", "v4.0.0", false, ComponentAll, "pull crowdsec"},
		{"unknown version held", "traefik", "", "v3.9.0", false, ComponentTraefik, ""},
		{"same major pulled", "traefik:latest", "v3.8.0", "v3.9.0", false, ComponentTraefik, "pull traefik"},
		{"major allowed", "traefik:latest", "v3.8.0", "v4.0.0", true, ComponentTraefik, "pull traefik"},
		{"line tag pulled", "traefik:v3", "", "v4.0.0", false, ComponentTraefik, "pull traefik"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			newFakeHost(t)
			quickUpdates(t)
			releases(c.latest)
			log := fakeTraefikDocker(t, c.label)
			a := answers.Defaults(answers.ModeFull)
			a.Dir = t.TempDir()
			a.Finalize()
			compose := "services:\n  traefik:\n    image: " + c.image + "\n  crowdsec:\n    image: crowdsecurity/crowdsec:latest\n  helper:\n    build: .\n"
			if err := os.WriteFile(filepath.Join(a.Dir, "docker-compose.yml"), []byte(compose), 0o644); err != nil {
				t.Fatal(err)
			}
			in := quiet()
			in.Compose = []string{"docker", "compose"}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := in.UpdateComponents(ctx, savedState(t, a), UpdateOptions{Component: c.component, Major: c.major}); err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(log)
			var pulls []string
			for _, l := range strings.Split(string(data), "\n") {
				if _, args, ok := strings.Cut(l, " pull"); ok {
					pulls = append(pulls, "pull"+args)
				}
			}
			if got := strings.Join(pulls, ","); got != c.pulled {
				t.Fatalf("pulled %q, want %q\n%s", got, c.pulled, data)
			}
		})
	}
}

func fakeSystemctl(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	scripts := map[string]string{
		"sudo":      "#!/bin/sh\nexec \"$@\"\n",
		"systemctl": "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$1\" in is-active) echo active ;; esac\n",
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestRestartAndStatusIncludeAdoptedUnits(t *testing.T) {
	cases := []struct {
		name    string
		mode    answers.Mode
		adopt   bool
		restart string
		status  string
	}{
		{"tm-native with adopted units", answers.ModeTMNative, true, "restart traefik-manager,restart proxy,restart crowdsec", "proxy,crowdsec,traefik-manager"},
		{"tm-native alone", answers.ModeTMNative, false, "restart traefik-manager", "traefik-manager"},
		{"agent binary with adopted units", answers.ModeAgentBinary, true, "restart tma,restart proxy,restart crowdsec", "proxy,crowdsec,tma"},
		{"full-native", answers.ModeFullNative, false, "restart traefik-manager,restart traefik", "traefik,traefik-manager"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			log := fakeSystemctl(t)
			a := answers.Defaults(c.mode)
			a.Finalize()
			st := state.New(a, "test", "")
			if c.adopt {
				st.Traefik = &state.NativeTraefik{Binary: "/opt/traefik/traefik", Unit: "proxy", Adopted: true}
				st.CrowdSec = &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}
			}
			in := quiet()
			var names []string
			for _, s := range in.Services(context.Background(), st) {
				if !strings.Contains(s.Name, ".path") {
					names = append(names, strings.TrimSuffix(s.Name, ".service"))
				}
			}
			if got := strings.Join(names, ","); got != c.status {
				t.Fatalf("status lists %q, want %q", got, c.status)
			}
			_ = os.Remove(log)
			if err := in.Control(context.Background(), st, "restart", ""); err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(log)
			if got := strings.ReplaceAll(strings.TrimSpace(string(data)), "\n", ","); got != c.restart {
				t.Fatalf("restart ran %q, want %q", got, c.restart)
			}
		})
	}
}

func TestPollingDockerCallsNeverPromptAndTimeOut(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	for name, body := range map[string]string{
		"sudo":   "#!/bin/sh\necho \"sudo $*\" >> " + log + "\n[ \"$1\" = -n ] && shift\nexec \"$@\"\n",
		"docker": "#!/bin/sh\nexec sleep 30\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	saved := dockerCallTimeout
	t.Cleanup(func() { dockerCallTimeout = saved; host.UseDockerSudo(false) })
	dockerCallTimeout = 200 * time.Millisecond
	host.UseDockerSudo(true)
	a := dockerAnswers(t)
	if err := os.WriteFile(filepath.Join(a.Dir, "docker-compose.yml"), []byte("services:\n  traefik-manager:\n    image: x/traefik-manager\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := state.New(a, "test", "sudo docker compose")
	in := quiet()
	in.Compose = []string{"sudo", "docker", "compose"}
	start := time.Now()
	if _, err := in.appContainer(context.Background(), st, map[string]string{"traefik-manager": "x/traefik-manager"}); err == nil {
		t.Fatal("a hung compose ps must fail")
	}
	if _, _, known := in.appState(context.Background(), st, "c1"); known {
		t.Fatal("a hung inspect must read as unknown")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("the calls took %s", time.Since(start))
	}
	data, _ := os.ReadFile(log)
	if os.Geteuid() != 0 {
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if !strings.HasPrefix(line, "sudo -n ") {
				t.Fatalf("polling must use sudo -n, ran %q", line)
			}
		}
		if strings.Count(string(data), "\n") != 2 {
			t.Fatalf("want two sudo calls, got:\n%s", data)
		}
	}
}

func TestComposeServicePicksTheSameServiceEveryTime(t *testing.T) {
	images := map[string]string{"zeta": "ghcr.io/chr0nzz/traefik-manager:latest", "alpha": "ghcr.io/chr0nzz/traefik-manager:beta", "mid": "ghcr.io/chr0nzz/traefik-manager:1"}
	for i := 0; i < 50; i++ {
		if svc, _ := composeService(images, "traefik-manager"); svc != "alpha" {
			t.Fatalf("picked %s", svc)
		}
	}
}

func TestCheckAndStatusMentionAnUnfinishedBuild(t *testing.T) {
	bin := t.TempDir()
	for name, body := range map[string]string{
		"sudo":      "#!/bin/sh\nexec \"$@\"\n",
		"systemctl": "#!/bin/sh\necho active\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	newFakeHost(t)
	for _, pending := range []bool{true, false} {
		a := answers.Defaults(answers.ModeTMNative)
		a.Native.Port = appPort(t, 0)
		a.Finalize()
		st := state.New(a, "test", "")
		st.BuildPending = pending
		var out bytes.Buffer
		in := &Installer{UI: ui.NewPlain(&out)}
		if err := in.UpdateComponents(context.Background(), st, UpdateOptions{Check: true}); err != nil {
			t.Fatal(err)
		}
		if err := in.Status(context.Background(), st); err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(out.String(), "build finished"); got != map[bool]int{true: 2, false: 0}[pending] {
			t.Fatalf("pending %v: mentioned %d times:\n%s", pending, got, out.String())
		}
	}
}

func TestRestartKeepsGoingAndJoinsErrors(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	scripts := map[string]string{
		"sudo":      "#!/bin/sh\nexec \"$@\"\n",
		"systemctl": "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$2\" in traefik-manager|crowdsec) exit 1 ;; esac\n",
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	a := answers.Defaults(answers.ModeTMNative)
	a.Finalize()
	st := state.New(a, "test", "")
	st.Traefik = &state.NativeTraefik{Binary: "/opt/traefik/traefik", Unit: "proxy", Adopted: true}
	st.CrowdSec = &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}
	err := quiet().Control(context.Background(), st, "restart", "")
	if err == nil {
		t.Fatal("restart reported no error")
	}
	for _, unit := range []string{"traefik-manager", "crowdsec"} {
		if !strings.Contains(err.Error(), unit) {
			t.Fatalf("error %q does not name %s", err, unit)
		}
	}
	if strings.Contains(err.Error(), "proxy") {
		t.Fatalf("error %q names the unit that restarted", err)
	}
	data, _ := os.ReadFile(log)
	if got := strings.ReplaceAll(strings.TrimSpace(string(data)), "\n", ","); got != "restart traefik-manager,restart proxy,restart crowdsec" {
		t.Fatalf("restart ran %q", got)
	}
}

func TestControlTargetsOnSystemd(t *testing.T) {
	cases := []struct {
		mode   answers.Mode
		adopt  bool
		action string
		target string
		want   string
		err    string
	}{
		{answers.ModeTMNative, true, "restart", "tm", "restart traefik-manager", ""},
		{answers.ModeTMNative, true, "restart", "app", "restart traefik-manager", ""},
		{answers.ModeTMNative, true, "restart", "traefik-manager", "restart traefik-manager", ""},
		{answers.ModeTMNative, true, "restart", "traefik", "restart proxy", ""},
		{answers.ModeTMNative, true, "restart", "proxy", "restart proxy", ""},
		{answers.ModeTMNative, true, "restart", "crowdsec", "restart crowdsec", ""},
		{answers.ModeTMNative, true, "stop", "crowdsec.service", "stop crowdsec", ""},
		{answers.ModeTMNative, true, "restart", "tma", "", "run tm restart tm"},
		{answers.ModeTMNative, false, "restart", "traefik", "", "does not manage Traefik"},
		{answers.ModeTMNative, false, "start", "crowdsec", "", "does not manage CrowdSec"},
		{answers.ModeTMNative, true, "restart", "sshd", "", `unknown target "sshd"`},
		{answers.ModeTMNative, true, "stop", "../sshd", "", "unknown target"},
		{answers.ModeFullNative, false, "restart", "traefik", "restart traefik", ""},
		{answers.ModeFullNative, false, "restart", "tm", "restart traefik-manager", ""},
		{answers.ModeFullNative, false, "restart", "crowdsec", "", "does not manage CrowdSec"},
		{answers.ModeAgentBinary, true, "restart", "tma", "restart tma", ""},
		{answers.ModeAgentBinary, true, "restart", "app", "restart tma", ""},
		{answers.ModeAgentBinary, true, "restart", "traefik", "restart proxy", ""},
		{answers.ModeAgentBinary, true, "restart", "tm", "", "run tm restart tma"},
		{answers.ModeAgentBinary, false, "restart", "traefik", "", "does not manage Traefik"},
	}
	for _, c := range cases {
		t.Run(string(c.mode)+" "+c.action+" "+c.target, func(t *testing.T) {
			log := fakeSystemctl(t)
			a := answers.Defaults(c.mode)
			a.Finalize()
			st := state.New(a, "test", "")
			if c.adopt {
				st.Traefik = &state.NativeTraefik{Binary: "/opt/traefik/traefik", Unit: "proxy", Adopted: true}
				st.CrowdSec = &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}
			}
			err := quiet().Control(context.Background(), st, c.action, c.target)
			data, _ := os.ReadFile(log)
			got := strings.TrimSpace(string(data))
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("want error %q, got %v", c.err, err)
				}
				if got != "" {
					t.Fatalf("refused target still ran %q", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("ran %q, want %q", got, c.want)
			}
		})
	}
}

func fakeCompose(t *testing.T, services string) (string, []string) {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	list := "printf '" + services + "'; exit 0"
	if services == "FAIL" {
		list = "echo broken >&2; exit 1"
	}
	script := "#!/bin/sh\nwhile [ \"$1\" != \"-f\" ]; do shift; done\nshift 2\nif [ \"$1 $2\" = \"config --services\" ]; then " + list + "; fi\necho \"$*\" >> " + log + "\n"
	path := filepath.Join(bin, "compose")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return log, []string{path}
}

func TestControlTargetsOnDocker(t *testing.T) {
	cases := []struct {
		mode     answers.Mode
		crowdsec bool
		action   string
		target   string
		want     string
		err      string
		services string
	}{
		{answers.ModeFull, true, "restart", "", "restart", "", ""},
		{answers.ModeFull, true, "restart", "tm", "restart traefik-manager", "", ""},
		{answers.ModeFull, true, "restart", "app", "restart traefik-manager", "", ""},
		{answers.ModeFull, true, "restart", "traefik-manager", "restart traefik-manager", "", ""},
		{answers.ModeFull, true, "restart", "traefik", "restart traefik", "", ""},
		{answers.ModeFull, true, "restart", "crowdsec", "restart crowdsec", "", ""},
		{answers.ModeFull, true, "start", "crowdsec", "up -d crowdsec", "", ""},
		{answers.ModeFull, true, "restart", "whoami", "restart whoami", "", ""},
		{answers.ModeFull, true, "restart", "tma", "", "run tm restart tm", ""},
		{answers.ModeFull, false, "restart", "crowdsec", "", "does not manage CrowdSec", ""},
		{answers.ModeFull, true, "restart", "nope", "", `unknown target "nope"`, ""},
		{answers.ModeTMDocker, false, "restart", "traefik", "", "does not manage Traefik", ""},
		{answers.ModeTMDocker, false, "restart", "traefik", "restart traefik", "", "traefik\\ntraefik-manager\\n"},
		{answers.ModeFull, true, "restart", "whoami", "", "list the compose services", "FAIL"},
		{answers.ModeFull, true, "restart", "--help", "", "list the compose services", "FAIL"},
		{answers.ModeAgentDocker, false, "restart", "tma", "restart traefik-manager-agent", "", ""},
		{answers.ModeAgentDocker, false, "stop", "traefik-manager-agent", "stop traefik-manager-agent", "", ""},
		{answers.ModeAgentDocker, false, "restart", "tm", "", "run tm restart tma", ""},
		{answers.ModeAgentDocker, false, "restart", "traefik", "", "does not manage Traefik", ""},
		{answers.ModeAgentDockerTraefik, false, "restart", "traefik", "restart traefik", "", ""},
	}
	for _, c := range cases {
		t.Run(string(c.mode)+" "+c.action+" "+c.target, func(t *testing.T) {
			a := answers.Defaults(c.mode)
			if c.crowdsec {
				a.CrowdSec.Mode = answers.CrowdSecInstall
			}
			a.Dir = t.TempDir()
			a.Finalize()
			st := state.New(a, "test", "")
			services := c.services
			if services == "" {
				services = "traefik-manager\\nwhoami\\n"
			}
			log, compose := fakeCompose(t, services)
			in := quiet()
			in.Compose = compose
			err := in.Control(context.Background(), st, c.action, c.target)
			data, _ := os.ReadFile(log)
			got := strings.TrimSpace(string(data))
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("want error %q, got %v", c.err, err)
				}
				if got != "" {
					t.Fatalf("refused target still ran %q", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("ran %q, want %q", got, c.want)
			}
		})
	}
}

func TestDockerTraefikHoldWhenLookupsFail(t *testing.T) {
	digest := "traefik@sha256:" + strings.Repeat("a", 64)
	cases := []struct {
		name, image, label, component, pulled string
		releaseFails                          bool
	}{
		{"unknown version held in all", "traefik:latest", "", ComponentAll, "pull crowdsec", false},
		{"unparsable label held", "traefik:latest", "3.8", ComponentTraefik, "", false},
		{"container lookup fails", "traefik:latest", "psfail", ComponentTraefik, "", false},
		{"release lookup fails", "traefik:latest", "v3.8.0", ComponentTraefik, "", true},
		{"release lookup fails in all", "traefik:latest", "v3.8.0", ComponentAll, "pull crowdsec", true},
		{"digest pinned pulled", digest, "", ComponentTraefik, "pull traefik", true},
		{"tag and digest pulled", "traefik:latest@sha256:" + strings.Repeat("b", 64), "", ComponentTraefik, "pull traefik", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			newFakeHost(t)
			quickUpdates(t)
			releases("v4.0.0")
			if c.releaseFails {
				latestRelease = func(context.Context, string) (string, error) { return "", errors.New("offline") }
			}
			log := fakeTraefikDocker(t, c.label)
			a := answers.Defaults(answers.ModeFull)
			a.Dir = t.TempDir()
			a.Finalize()
			compose := "services:\n  traefik:\n    image: " + c.image + "\n  crowdsec:\n    image: crowdsecurity/crowdsec:latest\n"
			if err := os.WriteFile(filepath.Join(a.Dir, "docker-compose.yml"), []byte(compose), 0o644); err != nil {
				t.Fatal(err)
			}
			in := quiet()
			in.Compose = []string{"docker", "compose"}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := in.UpdateComponents(ctx, savedState(t, a), UpdateOptions{Component: c.component}); err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(log)
			var pulls []string
			for _, l := range strings.Split(string(data), "\n") {
				if _, args, ok := strings.Cut(l, " pull"); ok {
					pulls = append(pulls, "pull"+args)
				}
			}
			if got := strings.Join(pulls, ","); got != c.pulled {
				t.Fatalf("pulled %q, want %q\n%s", got, c.pulled, data)
			}
		})
	}
}

func TestSwitchChannelNamesTheSectionToFix(t *testing.T) {
	a := answers.Defaults(answers.ModeAgentDocker)
	a.Dir = t.TempDir()
	a.Restart.Method = answers.RestartProxy
	a.Finalize()
	a.Restart.DockerHost = "unix:///var/run/docker.sock"
	st := savedState(t, a)
	err := quiet().SwitchChannel(context.Background(), st, answers.ChannelBeta)
	if err == nil || !strings.Contains(err.Error(), "use restart.method: socket") || !strings.Contains(err.Error(), "tm reconfigure --section restart") {
		t.Fatalf("err = %v", err)
	}
}

func TestReconfigureNamesTheSectionToFix(t *testing.T) {
	newFakeHost(t)
	a := answers.Defaults(answers.ModeFull)
	a.Dir = t.TempDir()
	a.TLS.Method = answers.TLSHTTP
	a.TLS.Email = "admin@example.com"
	a.Finalize()
	st := savedState(t, a)
	err := quiet().Reconfigure(context.Background(), st, func(a *answers.Answers) error {
		a.TLS.Email = "admin@exa mple.com"
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "tls.email") || !strings.Contains(err.Error(), "tm reconfigure --section tls") {
		t.Fatalf("err = %v", err)
	}
}
