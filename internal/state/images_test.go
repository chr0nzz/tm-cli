package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

func TestAdoptDetectsACustomImage(t *testing.T) {
	for _, tc := range []struct {
		service, image string
		want           answers.Images
		channel        string
	}{
		{"traefik-manager", "registry.example.test/traefik-manager:dev", answers.Images{Registry: "registry.example.test", Tag: "dev"}, answers.ChannelStable},
		{"traefik-manager", "registry.example.test:5000/team/traefik-manager:beta", answers.Images{Registry: "registry.example.test:5000/team"}, answers.ChannelBeta},
		{"traefik-manager-agent", "registry.example.test/traefik-manager-agent:dev", answers.Images{Registry: "registry.example.test", Tag: "dev"}, answers.ChannelStable},
		{"traefik-manager", "ghcr.io/chr0nzz/traefik-manager:latest", answers.Images{}, answers.ChannelStable},
		{"traefik-manager", "ghcr.io/chr0nzz/traefik-manager:1.12.0", answers.Images{}, answers.ChannelStable},
		{"traefik-manager", "x/traefik-manager@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", answers.Images{}, answers.ChannelStable},
		{"traefik-manager", "x/traefik-manager:-bad", answers.Images{Registry: "x"}, answers.ChannelStable},
	} {
		dir := t.TempDir()
		isolate(t)
		compose := "services:\n  " + tc.service + ":\n    image: " + tc.image + "\n    ports:\n      - \"5000:5000\"\n"
		if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte(compose), 0o644); err != nil {
			t.Fatal(err)
		}
		st, _, err := Adopt(dir)
		if err != nil {
			t.Fatalf("%s: %v", tc.image, err)
		}
		if st.Answers.Images != tc.want || st.Answers.Channel != tc.channel {
			t.Errorf("%s: got %+v %s, want %+v %s", tc.image, st.Answers.Images, st.Answers.Channel, tc.want, tc.channel)
		}
	}
}

func TestStateKeepsTheCustomImages(t *testing.T) {
	isolate(t)
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = t.TempDir()
	a.Images = answers.Images{Registry: "registry.example.test", Tag: "dev"}
	st := New(a, "test", "docker compose")
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "registry: registry.example.test") {
		t.Fatalf("images not stored:\n%s", raw)
	}
	got, err := Load(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Answers.Images != a.Images {
		t.Fatalf("got %+v", got.Answers.Images)
	}
}
