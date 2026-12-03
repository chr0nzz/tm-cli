package answers

import (
	"strings"
	"testing"
)

func TestValidRegistry(t *testing.T) {
	good := []string{"registry.example.test", "registry.example.test:5000", "registry.example.test:5000/team", "192.0.2.10:5000", "localhost:5000/a/b", "example", "registry.example.test/team-a/sub_b"}
	for _, s := range good {
		if err := ValidRegistry(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	bad := []string{"", "https://registry.example.test", "registry.example.test/", "Registry.example.test", "registry example", "registry.example.test@sha256", "registry.example.test;id", "$(id)", "registry.example.test\nimage: x", "registry.example.test:99999", "registry.example.test:0", "-registry.example.test", "registry.example.test//team", "registry.example.test/../x", "registry.example.test/team:dev", strings.Repeat("a", 201)}
	for _, s := range bad {
		if err := ValidRegistry(s); err == nil {
			t.Errorf("%q: expected a refusal", s)
		}
	}
}

func TestValidImageTag(t *testing.T) {
	for _, s := range []string{"dev", "latest", "v1.16.2", "1.16.2-test_1", "_x", strings.Repeat("a", 128)} {
		if err := ValidImageTag(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"", ".dev", "-dev", "dev tag", "dev@sha256", "dev:1", "dev;id", "$(id)", "dev\n", strings.Repeat("a", 129)} {
		if err := ValidImageTag(s); err == nil {
			t.Errorf("%q: expected a refusal", s)
		}
	}
}

func TestParseRegistryAndTagDefault(t *testing.T) {
	for _, s := range []string{ImagesDefault, DefaultRegistry} {
		if r, err := ParseRegistry(s); err != nil || r != "" {
			t.Errorf("%q: got %q %v", s, r, err)
		}
	}
	if r, err := ParseRegistry("registry.example.test/team"); err != nil || r != "registry.example.test/team" {
		t.Errorf("got %q %v", r, err)
	}
	if tag, err := ParseImageTag(ImagesDefault); err != nil || tag != "" {
		t.Errorf("got %q %v", tag, err)
	}
	if _, err := ParseImageTag("dev tag"); err == nil {
		t.Error("expected a refusal")
	}
}

func TestImageRefs(t *testing.T) {
	a := Defaults(ModeTMDocker)
	if a.ManagerImageRef() != ManagerImage+":latest" || a.AgentImageRef() != AgentImage+":latest" {
		t.Fatalf("default refs changed: %s %s", a.ManagerImageRef(), a.AgentImageRef())
	}
	a.Channel = ChannelBeta
	if a.ManagerImageRef() != ManagerImage+":beta" {
		t.Fatalf("beta ref: %s", a.ManagerImageRef())
	}
	a.Images = Images{Registry: "registry.example.test/team", Tag: "dev"}
	if a.ManagerImageRef() != "registry.example.test/team/traefik-manager:dev" || a.AgentImageRef() != "registry.example.test/team/traefik-manager-agent:dev" {
		t.Fatalf("custom refs: %s %s", a.ManagerImageRef(), a.AgentImageRef())
	}
	a.Images.Tag = ""
	if a.ManagerImageRef() != "registry.example.test/team/traefik-manager:beta" {
		t.Fatalf("registry without tag follows the channel: %s", a.ManagerImageRef())
	}
	a.Images = Images{Tag: "dev"}
	if a.ManagerImageRef() != ManagerImage+":dev" {
		t.Fatalf("tag without registry: %s", a.ManagerImageRef())
	}
	ag := Defaults(ModeAgentDocker)
	ag.Images = Images{Registry: "registry.example.test"}
	if ag.AppImageRef() != "registry.example.test/traefik-manager-agent:latest" {
		t.Fatalf("agent app ref: %s", ag.AppImageRef())
	}
}

func validDocker(mode Mode) *Answers {
	a := Defaults(mode)
	a.Domain = "example.com"
	a.TLS.Email = "me@example.com"
	a.Finalize()
	return a
}

func TestValidateImagesByMode(t *testing.T) {
	for _, m := range Modes {
		a := validDocker(m)
		a.Images = Images{Registry: "registry.example.test", Tag: "dev"}
		err := a.ValidateImages()
		if m.IsDocker() && err != nil {
			t.Errorf("%s: %v", m, err)
		}
		if !m.IsDocker() && (err == nil || !strings.Contains(err.Error(), "only applies to Docker installs")) {
			t.Errorf("%s: expected a refusal, got %v", m, err)
		}
		a.Images = Images{}
		if err := a.ValidateImages(); err != nil {
			t.Errorf("%s without images: %v", m, err)
		}
	}
	a := validDocker(ModeTMDocker)
	a.Images = Images{Registry: "registry.example.test\nx: y"}
	if err := a.Validate(); err == nil {
		t.Fatal("Validate must refuse a bad registry")
	}
	a.Images = Images{Tag: "dev tag"}
	if err := a.Validate(); err == nil {
		t.Fatal("Validate must refuse a bad tag")
	}
}

func TestImagesRoundTrip(t *testing.T) {
	a := validDocker(ModeTMDocker)
	plain, err := a.Dump()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "images") || strings.Contains(string(plain), "registry") {
		t.Fatalf("default answers must not mention images:\n%s", plain)
	}
	a.Images = Images{Registry: "registry.example.test", Tag: "dev"}
	data, err := a.Dump()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Images != a.Images {
		t.Fatalf("got %+v from:\n%s", got.Images, data)
	}
}

func TestImagesFromRef(t *testing.T) {
	cases := map[string]Images{
		"registry.example.test/traefik-manager:dev":             {Registry: "registry.example.test", Tag: "dev"},
		"registry.example.test:5000/team/traefik-manager-agent": {Registry: "registry.example.test:5000/team"},
		"registry.example.test/traefik-manager:latest":          {Registry: "registry.example.test"},
		"registry.example.test/traefik-manager:beta":            {Registry: "registry.example.test"},
	}
	for ref, want := range cases {
		got, ok := ImagesFromRef(ref)
		if !ok || got != want {
			t.Errorf("%s: got %+v %v, want %+v", ref, got, ok, want)
		}
	}
	for _, ref := range []string{"ghcr.io/chr0nzz/traefik-manager:latest", "ghcr.io/chr0nzz/traefik-manager:v1.15.9", "traefik-manager:dev", "registry.example.test/traefik-manager@sha256:abc", "registry.example.test/other:dev", "${REG}/traefik-manager:dev"} {
		if got, ok := ImagesFromRef(ref); ok {
			t.Errorf("%s: got %+v, want no custom images", ref, got)
		}
	}
}
