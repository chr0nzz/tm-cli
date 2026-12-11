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

func strp(s string) *string { return &s }

func composeRecorder(t *testing.T) ([]string, func() string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "compose.log")
	script := filepath.Join(dir, "compose")
	body := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\ncase \" $* \" in *\" up \"*) exit 1;; esac\nexit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{script}, func() string {
		data, _ := os.ReadFile(log)
		return string(data)
	}
}

func writeCompose(t *testing.T, st *state.State) {
	t.Helper()
	if err := quiet().SwitchChannel(context.Background(), st, answers.ChannelBeta); err != nil {
		t.Fatal(err)
	}
	if err := quiet().SwitchChannel(context.Background(), st, answers.ChannelStable); err != nil {
		t.Fatal(err)
	}
}

func composeText(t *testing.T, st *state.State) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(st.Dir, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSwitchImagesSticksAcrossChannelSwitches(t *testing.T) {
	for _, mode := range []answers.Mode{answers.ModeTMDocker, answers.ModeAgentDocker} {
		a := answers.Defaults(mode)
		a.Dir = t.TempDir()
		a.Access.ViaTraefik = false
		a.Finalize()
		st := savedState(t, a)
		writeCompose(t, st)
		repo := "traefik-manager"
		if mode.IsAgent() {
			repo = "traefik-manager-agent"
		}
		ctx := context.Background()
		if err := quiet().SwitchImages(ctx, st, ImageChange{Registry: strp("registry.example.test/team"), Tag: strp("dev")}); err != nil {
			t.Fatal(err)
		}
		want := "image: registry.example.test/team/" + repo + ":dev\n"
		if c := composeText(t, st); !strings.Contains(c, want) {
			t.Fatalf("%s: want %q in:\n%s", mode, want, c)
		}
		st = reload(t, st)
		if st.Answers.Images != (answers.Images{Registry: "registry.example.test/team", Tag: "dev"}) {
			t.Fatalf("%s: not stored: %+v", mode, st.Answers.Images)
		}
		if err := quiet().SwitchChannel(ctx, st, answers.ChannelBeta); err != nil {
			t.Fatal(err)
		}
		st = reload(t, st)
		if c := composeText(t, st); !strings.Contains(c, want) || st.Answers.Channel != answers.ChannelBeta {
			t.Fatalf("%s: the channel switch dropped the custom image:\n%s", mode, c)
		}
		if err := quiet().SwitchImages(ctx, st, ImageChange{Tag: strp("")}); err != nil {
			t.Fatal(err)
		}
		st = reload(t, st)
		want = "image: registry.example.test/team/" + repo + ":beta\n"
		if c := composeText(t, st); !strings.Contains(c, want) {
			t.Fatalf("%s: want the channel tag back, %q in:\n%s", mode, want, c)
		}
		if err := quiet().SwitchImages(ctx, st, ImageChange{Registry: strp(""), Tag: strp("")}); err != nil {
			t.Fatal(err)
		}
		st = reload(t, st)
		want = "image: ghcr.io/chr0nzz/" + repo + ":beta\n"
		if c := composeText(t, st); !strings.Contains(c, want) || st.Answers.Images.Custom() {
			t.Fatalf("%s: want the public image back, %q in:\n%s", mode, want, c)
		}
	}
}

func TestSwitchImagesKeepsAdoptedAndEditedFiles(t *testing.T) {
	for _, adopted := range []bool{false, true} {
		a := dockerAnswers(t)
		st := savedState(t, a)
		file := filepath.Join(a.Dir, "docker-compose.yml")
		written := "services:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n"
		body := written
		st.Own("docker-compose.yml", []byte(written))
		st.Adopted = adopted
		if !adopted {
			body = written + "  mine:\n    image: alpine\n"
		}
		if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		err := quiet().SwitchImages(context.Background(), st, ImageChange{Registry: strp("registry.example.test"), Tag: strp("dev")})
		if err == nil || !strings.Contains(err.Error(), "tm reconfigure") || !strings.Contains(err.Error(), "registry.example.test/traefik-manager:dev") {
			t.Fatalf("adopted=%v: want a refusal naming the image, got %v", adopted, err)
		}
		if data, _ := os.ReadFile(file); string(data) != body || st.Answers.Images.Custom() {
			t.Fatalf("adopted=%v: the install changed", adopted)
		}
	}
}

func TestSwitchImagesRefusesNonDockerModes(t *testing.T) {
	for _, mode := range []answers.Mode{answers.ModeAgentBinary, answers.ModeTMNative, answers.ModeFullNative} {
		a := answers.Defaults(mode)
		a.Finalize()
		st := savedState(t, a)
		err := quiet().SwitchImages(context.Background(), st, ImageChange{Registry: strp("registry.example.test")})
		if err == nil || !strings.Contains(err.Error(), "only applies to Docker installs") {
			t.Fatalf("%s: want a refusal, got %v", mode, err)
		}
		if reload(t, st).Answers.Images.Custom() {
			t.Fatalf("%s: stored the registry", mode)
		}
	}
}

func TestUpdatePullsTheCustomImageAgain(t *testing.T) {
	a := dockerAnswers(t)
	a.Access.Port = "1"
	a.Images = answers.Images{Registry: "registry.example.test", Tag: "dev"}
	st := savedState(t, a)
	writeCompose(t, st)
	compose, log := composeRecorder(t)
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: compose}
	_ = in.UpdateComponents(context.Background(), st, UpdateOptions{Component: ComponentApp})
	if !strings.Contains(log(), "pull traefik-manager") {
		t.Fatalf("the app image was not pulled again:\n%s", log())
	}
	if !strings.Contains(composeText(t, st), "image: registry.example.test/traefik-manager:dev\n") {
		t.Fatal("compose lost the custom image")
	}
}

func TestReconfigurePullsWhenTheImageChanges(t *testing.T) {
	for _, change := range []bool{false, true} {
		a := dockerAnswers(t)
		a.Access.Port = "1"
		st := savedState(t, a)
		writeCompose(t, st)
		compose, log := composeRecorder(t)
		in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: compose, Yes: true}
		if change {
			in.Images = ImageChange{Registry: strp("registry.example.test"), Tag: strp("dev")}
		}
		_ = in.Reconfigure(context.Background(), st, func(*answers.Answers) error { return nil })
		pulled := strings.Contains(log(), "pull traefik-manager")
		if pulled != change {
			t.Fatalf("change=%v: pulled=%v:\n%s", change, pulled, log())
		}
		if change {
			if c := composeText(t, st); !strings.Contains(c, "image: registry.example.test/traefik-manager:dev\n") {
				t.Fatalf("compose not rewritten:\n%s", c)
			}
			if reload(t, st).Answers.Images.Registry != "registry.example.test" {
				t.Fatal("registry not stored")
			}
		}
	}
}

func TestComponentReportsShowTheCustomImage(t *testing.T) {
	a := dockerAnswers(t)
	st := savedState(t, a)
	writeCompose(t, st)
	for _, r := range quiet().ComponentReports(context.Background(), st, false) {
		if strings.Contains(r.Note, "custom image") {
			t.Fatalf("public install shows %+v", r)
		}
	}
	if err := quiet().SwitchImages(context.Background(), st, ImageChange{Registry: strp("registry.example.test"), Tag: strp("dev")}); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range quiet().ComponentReports(context.Background(), st, false) {
		if r.Name == "Traefik Manager" && r.Installed == "registry.example.test/traefik-manager:dev" && strings.Contains(r.Note, "not the public release") {
			found = true
		}
	}
	if !found {
		t.Fatal("the custom image is not reported")
	}
	if label := channelLabel(&st.Answers); !strings.Contains(label, "registry.example.test/traefik-manager:dev") {
		t.Fatalf("status channel line: %q", label)
	}
}

func TestUpdatePullsTheCustomAppWhateverTraefikDoes(t *testing.T) {
	newFakeHost(t)
	releases("v9.0.0", "v9.0.0")
	a := answers.Defaults(answers.ModeFull)
	a.Dir = t.TempDir()
	a.Domain = "example.com"
	a.TLS.Email = "me@example.com"
	a.Images = answers.Images{Registry: "registry.example.test", Tag: "dev"}
	a.Finalize()
	st := savedState(t, a)
	writeCompose(t, st)
	compose, log := composeRecorder(t)
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: compose}
	_ = in.UpdateComponents(context.Background(), st, UpdateOptions{Component: ComponentAll})
	var pull []string
	for _, line := range strings.Split(log(), "\n") {
		fields := strings.Fields(line)
		for i, f := range fields {
			if f == "pull" {
				pull = fields[i+1:]
			}
		}
	}
	if pull == nil {
		t.Fatalf("nothing was pulled:\n%s", log())
	}
	all := len(pull) == 0
	for _, s := range pull {
		all = all || s == "traefik-manager"
	}
	if !all {
		t.Fatalf("the app image was not pulled: pull %v", pull)
	}
	c := composeText(t, st)
	if !strings.Contains(c, "image: registry.example.test/traefik-manager:dev\n") || !strings.Contains(c, "image: traefik:latest\n") {
		t.Fatalf("compose:\n%s", c)
	}
}

func TestCustomImageOutputHidesAnInvalidStateValue(t *testing.T) {
	newFakeHost(t)
	a := answers.Defaults(answers.ModeFull)
	a.Dir = t.TempDir()
	a.Domain = "example.com"
	a.TLS.Email = "me@example.com"
	a.Finalize()
	st := savedState(t, a)
	writeCompose(t, st)
	st.Answers.Images = answers.Images{Registry: "registry.example.test/\x1b[31mevil", Tag: "dev\x1b]0;x\x07"}
	check := func(where, out string) {
		t.Helper()
		if strings.Contains(out, "\x1b[31m") || strings.Contains(out, "\x1b]0;") || strings.Contains(out, "\x07") || strings.Contains(out, "evil") {
			t.Fatalf("%s prints the raw state value: %q", where, out)
		}
		if !strings.Contains(out, "invalid image in tm-state") {
			t.Fatalf("%s: %q", where, out)
		}
	}
	check("status", channelLabel(&st.Answers))
	r, ok := customImageReport(st, nil)
	if !ok {
		t.Fatal("no report for a custom image")
	}
	check("report", r.Installed+" "+r.Note)
	compose, _ := composeRecorder(t)
	var out bytes.Buffer
	in := &Installer{UI: ui.NewPlain(&out), Compose: compose}
	if err := in.pullApp(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	check("pull", out.String())
}
