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

func TestProxyNotice(t *testing.T) {
	cases := []struct {
		name, env, version, advice string
		mode                       answers.Mode
	}{
		{"old settings, new manager", oldProxyEnv, "1.16.0", "tm reconfigure", answers.ModeTMDocker},
		{"old settings, newer manager", oldProxyEnv, "1.17.2", "tm reconfigure", answers.ModeFull},
		{"old settings, old manager", oldProxyEnv, "1.15.9", "tm update app", answers.ModeTMDocker},
		{"old settings, unknown manager", oldProxyEnv, "", "tm update app", answers.ModeTMDocker},
		{"new settings, new manager", newProxyEnv, "1.16.0", "", answers.ModeTMDocker},
		{"new settings, old manager", newProxyEnv, "1.15.9", "tm update app", answers.ModeTMDocker},
		{"new settings, unknown manager", newProxyEnv, "", "", answers.ModeTMDocker},
		{"old settings, agent", oldProxyEnv, "", "tm reconfigure", answers.ModeAgentDockerTraefik},
		{"new settings, agent", newProxyEnv, "", "", answers.ModeAgentDockerTraefik},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeHost(t)
			f.outputs = func(line string) (string, error) {
				if line == "docker exec traefik-manager cat /app/core/env.py" && c.version != "" {
					return "import os\nAPP_VERSION = \"" + c.version + "\"\n", nil
				}
				return "", errors.New("unavailable")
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
	}{
		{"image is new enough", answers.ChannelStable, "1.16.0", "1.16.0", nil, false, true},
		{"pull brings a newer one", answers.ChannelStable, "1.15.9", "1.16.0", nil, true, true},
		{"no image yet", answers.ChannelStable, "", "1.16.1", nil, true, true},
		{"still older after the pull", answers.ChannelStable, "1.15.9", "1.15.9", nil, true, false},
		{"version cannot be read", answers.ChannelStable, "", "", nil, true, false},
		{"pull fails", answers.ChannelStable, "1.15.9", "", errors.New("offline"), true, false},
		{"beta is always pulled", answers.ChannelBeta, "1.16.0", "1.16.0", nil, true, true},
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
				switch {
				case version == "":
					return "", errors.New("no image")
				case strings.HasPrefix(line, "docker image inspect"):
					return c.channel, nil
				case strings.HasPrefix(line, "docker run --rm --network none --entrypoint cat"):
					return "APP_VERSION = \"" + version + "\"\n", nil
				}
				return "", errors.New("unexpected " + line)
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
			if (f.index("docker pull ghcr.io/chr0nzz/traefik-manager:"+a.ImageTag()) >= 0) != c.pulls {
				t.Fatalf("ran: %v", f.ran)
			}
		})
	}
}

func TestSwitchChannelKeepsTheFileWhenTheImageIsOlder(t *testing.T) {
	f := newFakeHost(t)
	f.outputs = func(string) (string, error) { return "1.15.9", nil }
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
	f.outputs = func(string) (string, error) { return "1.15.9", nil }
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
