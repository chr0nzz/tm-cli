package installer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

const (
	oldProxyEnv = "      CONTAINERS: 1\n      POST: 1\n"
	newProxyEnv = "      ALLOW_RESTARTS: 1\n      POST: 1\n      CONTAINERS: 0\n      EVENTS: 0\n"
)

func proxyState(t *testing.T, mode answers.Mode, env string) *state.State {
	t.Helper()
	a := answers.Defaults(mode)
	a.Dir = t.TempDir()
	a.Mounts.StaticConfig = true
	a.Restart.Method = answers.RestartProxy
	a.Finalize()
	compose := "services:\n  socket-proxy:\n    image: tecnativa/docker-socket-proxy\n    environment:\n" + env
	if err := os.WriteFile(filepath.Join(a.Dir, "docker-compose.yml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	return state.New(a, "test", "docker compose")
}

func marker(version, line, prefix string) (string, error) {
	if !strings.HasPrefix(line, prefix) {
		return "", errors.New("unexpected " + line)
	}
	if strings.HasSuffix(line, " /app/core/docker_api.py") && version == "new" {
		return "import os\n\n\ndef restart(container: str):\n    pass\n", nil
	}
	if strings.HasSuffix(line, " /app/core/docker_api.py") && version == "other" {
		return "# def restart(container)\ndef refused(error):\n    pass\n", nil
	}
	if strings.HasSuffix(line, " /app/app.py") {
		return "import os\n", nil
	}
	return "", errors.New("no such file")
}

func TestProxyNotice(t *testing.T) {
	cases := []struct {
		name, env, version, advice string
		mode                       answers.Mode
	}{
		{"old settings, new manager", oldProxyEnv, "new", "tm reconfigure", answers.ModeTMDocker},
		{"old settings, newer manager", oldProxyEnv, "new", "tm reconfigure", answers.ModeFull},
		{"old settings, old manager", oldProxyEnv, "old", "tm update app", answers.ModeTMDocker},
		{"old settings, unknown manager", oldProxyEnv, "", "tm update app", answers.ModeTMDocker},
		{"new settings, new manager", newProxyEnv, "new", "", answers.ModeTMDocker},
		{"new settings, old manager", newProxyEnv, "old", "tm update app", answers.ModeTMDocker},
		{"new settings, unknown manager", newProxyEnv, "", "", answers.ModeTMDocker},
		{"old settings, agent", oldProxyEnv, "", "tm reconfigure", answers.ModeAgentDockerTraefik},
		{"new settings, agent", newProxyEnv, "", "", answers.ModeAgentDockerTraefik},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeHost(t)
			f.outputs = func(line string) (string, error) {
				if c.version == "" {
					return "", errors.New("unavailable")
				}
				return marker(c.version, line, "docker exec traefik-manager cat ")
			}
			var out bytes.Buffer
			in := &Installer{UI: ui.NewPlain(&out)}
			st := proxyState(t, c.mode, c.env)
			n := in.proxyNotice(context.Background(), st)
			if c.advice == "" {
				if n != nil {
					t.Fatalf("no notice expected: %+v", n)
				}
				return
			}
			if n == nil || n.Advice != c.advice {
				t.Fatalf("notice = %+v, want %q", n, c.advice)
			}
			in.warnProxy(context.Background(), st)
			if !strings.Contains(out.String(), c.advice) {
				t.Fatalf("output:\n%s", out.String())
			}
			found := false
			for _, check := range in.checks(context.Background(), st) {
				if check.Name == "socket proxy settings" {
					ok, _ := check.Run(context.Background())
					found = !ok && check.Soft && check.Advice == c.advice
				}
			}
			if !found {
				t.Error("doctor must report it as a warning")
			}
		})
	}
}

func TestEnsureProxySupport(t *testing.T) {
	cases := []struct {
		name, channel, before, after string
		pullErr                      error
		pulls, ok                    bool
		reason                       string
	}{
		{"image is new enough", answers.ChannelStable, "new", "new", nil, false, true, ""},
		{"pull brings a newer one", answers.ChannelStable, "old", "new", nil, true, true, ""},
		{"no image yet", answers.ChannelStable, "", "new", nil, true, true, ""},
		{"still older after the pull", answers.ChannelStable, "old", "old", nil, true, false, "is older"},
		{"version cannot be read", answers.ChannelStable, "", "", nil, true, false, "could not be checked"},
		{"pull fails", answers.ChannelStable, "old", "", errors.New("offline"), true, false, "offline"},
		{"an image without the change", answers.ChannelBeta, "other", "other", nil, true, false, "is older"},
		{"beta is always pulled", answers.ChannelBeta, "new", "new", nil, true, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeHost(t)
			version := c.before
			f.onRun = func(line string) error {
				if strings.HasPrefix(line, "docker pull ") {
					version = c.after
					return c.pullErr
				}
				return nil
			}
			f.outputs = func(line string) (string, error) {
				if version == "" {
					return "", errors.New("no image")
				}
				return marker(version, line, "docker run --rm --pull never --network none --read-only --cap-drop ALL --security-opt no-new-privileges --entrypoint cat ghcr.io/chr0nzz/traefik-manager:")
			}
			a := answers.Defaults(answers.ModeTMDocker)
			a.Dir = t.TempDir()
			a.Channel = c.channel
			a.Hosts.Manager = "tm.example.com"
			a.Mounts.StaticConfig = true
			a.Restart.Method = answers.RestartProxy
			a.Finalize()
			out, err := render.Render(render.Input{Answers: a, User: "alice"})
			if err != nil {
				t.Fatal(err)
			}
			err = (&Installer{UI: ui.NewPlain(&bytes.Buffer{})}).ensureProxySupport(context.Background(), a, out)
			if (err == nil) != c.ok {
				t.Fatalf("err = %v", err)
			}
			if err != nil && (!strings.Contains(err.Error(), c.reason) || c.reason != "is older" && strings.Contains(err.Error(), "older")) {
				t.Fatalf("err = %v, want %q", err, c.reason)
			}
			if (f.index("docker pull ghcr.io/chr0nzz/traefik-manager:"+a.ImageTag()) >= 0) != c.pulls {
				t.Fatalf("ran: %v", f.ran)
			}
		})
	}
}

func TestSwitchChannelKeepsTheFileWhenTheImageIsOlder(t *testing.T) {
	f := newFakeHost(t)
	f.outputs = func(string) (string, error) { return "", errors.New("no such file") }
	st := proxyState(t, answers.ModeTMDocker, oldProxyEnv)
	st.Answers.Hosts.Manager = "tm.example.com"
	st.Answers.Channel = answers.ChannelBeta
	path := filepath.Join(st.Dir, "docker-compose.yml")
	before, _ := os.ReadFile(path)
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	if err := in.SwitchChannel(context.Background(), st, answers.ChannelStable); err == nil {
		t.Fatal("expected a refusal")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) || st.Answers.Channel != answers.ChannelBeta {
		t.Fatal("the install must stay as it was")
	}
}

func TestReconfigureKeepsTheFileWhenTheImageIsOlder(t *testing.T) {
	t.Setenv("TM_REGISTRY", filepath.Join(t.TempDir(), "registry.yml"))
	f := newFakeHost(t)
	f.outputs = func(string) (string, error) { return "", errors.New("no such file") }
	st := proxyState(t, answers.ModeTMDocker, oldProxyEnv)
	st.Answers.Hosts.Manager = "tm.example.com"
	path := filepath.Join(st.Dir, "docker-compose.yml")
	before, _ := os.ReadFile(path)
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: []string{"false"}, Yes: true}
	err := in.Reconfigure(context.Background(), st, func(*answers.Answers) error { return nil })
	if err == nil || !strings.Contains(err.Error(), proxyMinVersion) {
		t.Fatalf("err = %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("docker-compose.yml must stay as it was")
	}
}

func TestInstallStopsWhenTheImageIsOlder(t *testing.T) {
	f := newFakeHost(t)
	f.outputs = func(string) (string, error) { return "", errors.New("no such file") }
	st := proxyState(t, answers.ModeTMDocker, oldProxyEnv)
	a := &st.Answers
	a.Dir = filepath.Join(t.TempDir(), "new")
	a.Hosts.Manager = "tm.example.com"
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: []string{"false"}, Yes: true}
	if _, err := in.Install(context.Background(), a, Options{}); err == nil || !strings.Contains(err.Error(), proxyMinVersion) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(a.Dir); err == nil {
		t.Fatal("nothing may be written")
	}
	if _, err := in.Install(context.Background(), a, Options{DryRun: true, OutputDir: t.TempDir()}); err != nil {
		t.Fatalf("a dry run needs no image: %v", err)
	}
}
