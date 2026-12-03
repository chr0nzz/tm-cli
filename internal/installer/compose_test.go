package installer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

func TestStoredComposeCommandIsNeverRunAsGiven(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(bin, "ran")
	for name, body := range map[string]string{
		"docker":  "#!/bin/sh\nexit 0\n",
		"wrapper": "#!/bin/sh\n: > " + marker + "\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = t.TempDir()
	a.Finalize()
	for stored, want := range map[string]string{
		filepath.Join(bin, "wrapper") + " compose": "docker compose",
		"wrapper":        "docker compose",
		"podman compose": "docker compose",
		"":               "docker compose",
		"docker-compose": "docker-compose",
	} {
		st := state.New(a, "test", stored)
		in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
		if err := in.prepare(st); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(in.Compose, " "); got != want {
			t.Errorf("%q resolved to %q, want %q", stored, got, want)
		}
		_, _ = in.composeOutput(context.Background(), a.Dir, "config")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the stored command ran")
	}
}

func TestComposeUsesTheOverrideFile(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\necho \"$*\" >> "+log+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cases := []struct {
		name  string
		setup func(dir string)
		want  string
		fails string
	}{
		{"none", func(string) {}, "compose -f DIR/docker-compose.yml pull", ""},
		{"override", func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, "docker-compose.override.yml"), []byte("services: {}\n"), 0o644)
		}, "compose -f DIR/docker-compose.yml -f DIR/docker-compose.override.yml pull", ""},
		{"compose override first", func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, "docker-compose.override.yml"), []byte("services: {}\n"), 0o644)
			_ = os.WriteFile(filepath.Join(dir, "compose.override.yml"), []byte("services: {}\n"), 0o644)
		}, "compose -f DIR/docker-compose.yml -f DIR/compose.override.yml pull", ""},
		{"writable by others", func(dir string) {
			p := filepath.Join(dir, "docker-compose.override.yml")
			_ = os.WriteFile(p, []byte("services: {}\n"), 0o644)
			_ = os.Chmod(p, 0o666)
		}, "", "can be changed by other users"},
		{"symbolic link", func(dir string) {
			p := filepath.Join(dir, "elsewhere.yml")
			_ = os.WriteFile(p, []byte("services: {}\n"), 0o644)
			_ = os.Symlink(p, filepath.Join(dir, "docker-compose.override.yml"))
		}, "", "not a regular file"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_ = os.Remove(log)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			c.setup(dir)
			in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: []string{"docker", "compose"}}
			err := in.compose(context.Background(), dir, "pull")
			data, _ := os.ReadFile(log)
			got := strings.ReplaceAll(strings.TrimSpace(string(data)), dir, "DIR")
			if c.fails != "" {
				if err == nil || !strings.Contains(err.Error(), c.fails) || got != "" {
					t.Fatalf("want a refusal with %q and nothing run, got %v, ran %q", c.fails, err, got)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("ran %q (%v), want %q", got, err, c.want)
			}
		})
	}
}
