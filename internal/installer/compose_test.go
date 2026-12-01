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
		"wrapper": "#!/bin/sh\ntouch " + marker + "\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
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
