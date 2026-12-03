package render

import (
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

func composeOf(t *testing.T, a *answers.Answers) string {
	t.Helper()
	out, err := Render(Input{Answers: a, User: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Files {
		if f.Path == "docker-compose.yml" {
			return f.Content
		}
	}
	t.Fatal("no docker-compose.yml")
	return ""
}

func dockerAnswers(mode answers.Mode) *answers.Answers {
	a := answers.Defaults(mode)
	a.Domain = "example.com"
	a.TLS.Email = "me@example.com"
	a.Hosts.Agent = "agent.example.com"
	a.SetSecret(answers.SecretTMAAPIKey, "k")
	a.Finalize()
	return a
}

func TestComposeUsesTheCustomImages(t *testing.T) {
	for _, m := range []answers.Mode{answers.ModeFull, answers.ModeTMDocker, answers.ModeAgentDocker, answers.ModeAgentDockerTraefik} {
		a := dockerAnswers(m)
		public := composeOf(t, a)
		want := "image: " + answers.ManagerImage + ":latest\n"
		if m.IsAgent() {
			want = "image: " + answers.AgentImage + ":latest\n"
		}
		if !strings.Contains(public, want) {
			t.Fatalf("%s: default image changed:\n%s", m, public)
		}
		a.Images = answers.Images{Registry: "registry.example.test/team", Tag: "dev"}
		custom := composeOf(t, a)
		want = "image: registry.example.test/team/traefik-manager:dev\n"
		if m.IsAgent() {
			want = "image: registry.example.test/team/traefik-manager-agent:dev\n"
		}
		if !strings.Contains(custom, want) {
			t.Fatalf("%s: want %q in:\n%s", m, want, custom)
		}
		if strings.Contains(custom, "ghcr.io/chr0nzz") {
			t.Fatalf("%s: public image left in:\n%s", m, custom)
		}
		if m.HasTraefik() && !strings.Contains(custom, "image: traefik:latest\n") {
			t.Fatalf("%s: Traefik must keep its own image:\n%s", m, custom)
		}
		if strings.Count(custom, "registry.example.test") != 1 {
			t.Fatalf("%s: only the app image moves to the custom registry:\n%s", m, custom)
		}
	}
}

func TestRenderRefusesBadImages(t *testing.T) {
	for _, images := range []answers.Images{
		{Registry: "registry.example.test\n    privileged: true"},
		{Tag: "dev\n    privileged: true"},
		{Registry: "registry.example.test/a b"},
	} {
		a := dockerAnswers(answers.ModeTMDocker)
		a.Images = images
		if _, err := Render(Input{Answers: a, User: "alice"}); err == nil {
			t.Fatalf("%+v: expected a refusal", images)
		}
	}
}
