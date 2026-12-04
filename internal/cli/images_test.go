package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImageFlagsAreHidden(t *testing.T) {
	for _, cmd := range []string{"install", "update", "reconfigure"} {
		out, err := run(t, cmd, "--help")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "--registry") || strings.Contains(out, "--image-tag") {
			t.Fatalf("%s --help shows the image flags:\n%s", cmd, out)
		}
	}
}

func TestImageFlagsRefuseBadValuesAndMixes(t *testing.T) {
	cases := map[string][]string{
		"without a scheme":                {"update", "--registry", "https://registry.example.test"},
		"not a valid registry":            {"update", "--registry", "registry.example.test/a b"},
		"not a valid tag":                 {"update", "--image-tag", "dev;id"},
		"cannot be combined with --check": {"update", "--registry", "registry.example.test", "--check"},
		"apply to the app":                {"update", "traefik", "--image-tag", "dev"},
	}
	for want, args := range cases {
		_, err := run(t, args...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: expected %q, got %v", args, want, err)
		}
	}
}

func TestInstallDryRunUsesTheCustomImages(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.yml")
	if err := os.WriteFile(p, []byte("mode: agent-docker\ndir: "+filepath.Join(dir, "stack")+"\nsecrets:\n  TMA_API_KEY: k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	dump := filepath.Join(dir, "dump.yml")
	if _, err := run(t, "install", "--answers", p, "--dry-run", "--output", out, "--registry", "registry.example.test", "--image-tag", "dev", "--dump-answers", dump); err != nil {
		t.Fatal(err)
	}
	var compose []byte
	_ = filepath.Walk(out, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Name() == "docker-compose.yml" {
			compose, _ = os.ReadFile(path)
		}
		return nil
	})
	if !strings.Contains(string(compose), "image: registry.example.test/traefik-manager-agent:dev\n") {
		t.Fatalf("compose:\n%s", compose)
	}
	data, _ := os.ReadFile(dump)
	if !strings.Contains(string(data), "registry: registry.example.test") || !strings.Contains(string(data), "tag: dev") {
		t.Fatalf("dump:\n%s", data)
	}
}

func TestInstallRefusesImagesForNonDockerModes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.yml")
	if err := os.WriteFile(p, []byte("mode: agent-binary\nsecrets:\n  TMA_API_KEY: k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, "install", "--answers", p, "--dry-run", "--output", filepath.Join(dir, "out"), "--registry", "registry.example.test")
	if err == nil || !strings.Contains(err.Error(), "only applies to Docker installs") {
		t.Fatalf("got %v", err)
	}
}
