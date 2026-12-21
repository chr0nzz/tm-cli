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
		got := renderedFile(t, c.in, c.path)
		if got == "" {
			t.Fatalf("%s: %s not rendered", c.name, c.path)
		}
		if n := strings.Count(got, c.want); n != c.count {
			t.Errorf("%s: %q appears %d times in %s:\n%s", c.name, c.want, n, c.path, got)
		}
	}
}
