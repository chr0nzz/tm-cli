package render

import (
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

func renderedFile(t *testing.T, in Input, path string) string {
	t.Helper()
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Files {
		if f.Path == path {
			return f.Content
		}
	}
	return ""
}

func TestTrustedProxiesReachTheApp(t *testing.T) {
	ref := "      - TRUSTED_PROXIES=${TRUSTED_PROXIES:-}\n"
	unit := "Environment=\"TRUSTED_PROXIES=127.0.0.1,::1\"\n"
	nativeTraefik := answers.Defaults(answers.ModeTMDocker)
	nativeTraefik.Restart.TraefikSystemd = true
	cases := []struct {
		name  string
		in    Input
		path  string
		want  string
		count int
	}{
		{"full", Input{Answers: answers.Defaults(answers.ModeFull)}, "docker-compose.yml", ref, 1},
		{"tm-docker", Input{Answers: answers.Defaults(answers.ModeTMDocker)}, "docker-compose.yml", ref, 1},
		{"tm-docker with a native traefik", Input{Answers: nativeTraefik, ContainerUser: "999:999"}, "docker-compose.yml", ref, 1},
		{"tm-native", Input{Answers: answers.Defaults(answers.ModeTMNative), User: testUser}, NativeUnitPath, unit, 1},
		{"full-native", Input{Answers: answers.Defaults(answers.ModeFullNative)}, NativeUnitPath, unit, 1},
		{"agent-docker", Input{Answers: answers.Defaults(answers.ModeAgentDocker)}, "docker-compose.yml", "TRUSTED_PROXIES", 0},
		{"agent-docker-traefik", Input{Answers: answers.Defaults(answers.ModeAgentDockerTraefik)}, "docker-compose.yml", "TRUSTED_PROXIES", 0},
		{"agent-binary", Input{Answers: answers.Defaults(answers.ModeAgentBinary)}, AgentUnitPath, "TRUSTED_PROXIES", 0},
	}
	for _, c := range cases {
		c.in.Answers.Finalize()
		c.in.Proxies = ""
		got := renderedFile(t, c.in, c.path)
		if got == "" {
			t.Fatalf("%s: %s not rendered", c.name, c.path)
		}
		if n := strings.Count(got, c.want); n != c.count {
			t.Errorf("%s: %q appears %d times in %s:\n%s", c.name, c.want, n, c.path, got)
		}
	}
}

func TestNativeUnitTakesTheChosenTrustedProxies(t *testing.T) {
	for _, mode := range []answers.Mode{answers.ModeTMNative, answers.ModeFullNative} {
		base := Input{Answers: answers.Defaults(mode), User: testUser}
		base.Answers.Finalize()

		chosen := base
		chosen.Proxies = answers.V1TrustedProxies
		got := renderedFile(t, chosen, NativeUnitPath)
		if strings.Count(got, "TRUSTED_PROXIES") != 1 || !strings.Contains(got, "Environment=\"TRUSTED_PROXIES="+answers.V1TrustedProxies+"\"\n") {
			t.Fatalf("%s: chosen value not rendered:\n%s", mode, got)
		}

		omit := base
		omit.NoProxies = true
		omit.Proxies = "10.0.0.1"
		got = renderedFile(t, omit, NativeUnitPath)
		if strings.Contains(got, "TRUSTED_PROXIES") || !strings.Contains(got, "SETTINGS_PATH=") || !strings.Contains(got, "\nEnvironment=\"COOKIE_SECURE=false\"\n") {
			t.Fatalf("%s: omitted value still rendered:\n%s", mode, got)
		}

		for _, bad := range []string{"*", "0.0.0.0/0", "10.0.0.1\"\nExecStartPre=/bin/sh", "10.0.0.1 %h"} {
			in := base
			in.Proxies = bad
			if _, err := Render(in); err == nil {
				t.Fatalf("%s: rendered %q", mode, bad)
			}
		}
	}
}
