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
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

func nativeTraefikState(t *testing.T, unit string) *state.State {
	t.Helper()
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = t.TempDir()
	a.Hosts.Manager = "manager.example.test"
	a.Config = answers.Config{Layout: answers.LayoutDirectory, Dir: "/srv/tm-test-dynamic"}
	a.Mounts = answers.Mounts{StaticConfig: true, StaticConfigPath: "/srv/tm-test-traefik.yml"}
	a.Restart = answers.Restart{Method: answers.RestartPoisonPill, TraefikSystemd: true, TraefikService: unit, SignalFile: "/srv/tm-test-signals/restart.sig"}
	a.CrowdSec = answers.CrowdSec{Mode: answers.CrowdSecConnect, LAPIURL: "http://127.0.0.1:8081"}
	a.Access.Port = "5955"
	a.Finalize()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	return state.New(a, "test", "docker compose")
}

func dockerTraefikState(t *testing.T) *state.State {
	t.Helper()
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = t.TempDir()
	a.Hosts.Manager = "manager.example.test"
	a.Finalize()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	return state.New(a, "test", "docker compose")
}

func adoptedTraefik(unit string) func(string) (*state.NativeTraefik, error) {
	return func(name string) (*state.NativeTraefik, error) {
		if name != unit {
			return nil, errors.New("asked for unit " + name)
		}
		return &state.NativeTraefik{Binary: "/usr/local/bin/traefik", Unit: unit, Adopted: true}, nil
	}
}

func TestRecordNativeComponentsAtInstall(t *testing.T) {
	newFakeHost(t)
	detectTraefik = adoptedTraefik("traefik@main")
	detectCrowdSec = func() (*state.NativeCrowdSec, error) {
		return &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}, nil
	}
	st := nativeTraefikState(t, "traefik@main")
	quiet().recordNativeComponents(st)
	if st.Traefik == nil || st.Traefik.Unit != "traefik@main" || st.Traefik.Binary != "/usr/local/bin/traefik" {
		t.Fatalf("traefik %+v", st.Traefik)
	}
	if st.CrowdSec == nil || st.CrowdSec.Unit != "crowdsec" {
		t.Fatalf("crowdsec %+v", st.CrowdSec)
	}

	st = nativeTraefikState(t, "traefik@main")
	st.Answers.CrowdSec = answers.CrowdSec{Mode: answers.CrowdSecNone}
	quiet().recordNativeComponents(st)
	if st.CrowdSec != nil {
		t.Fatal("CrowdSec must not be recorded when Traefik Manager does not use it")
	}

	st = nativeTraefikState(t, "traefik@main")
	detectTraefik = func(string) (*state.NativeTraefik, error) { return nil, state.ErrNotFound }
	var buf bytes.Buffer
	(&Installer{UI: ui.NewPlain(&buf)}).recordNativeComponents(st)
	if st.Traefik != nil || !strings.Contains(buf.String(), "does not update Traefik") {
		t.Fatalf("%+v %s", st.Traefik, buf.String())
	}
}

func TestAdoptNativeOnTMDockerWithNativeTraefik(t *testing.T) {
	newFakeHost(t)
	detectTraefik = adoptedTraefik("proxy")
	detectCrowdSec = func() (*state.NativeCrowdSec, error) {
		return &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}, nil
	}
	st := nativeTraefikState(t, "proxy")
	if err := quiet().adoptNative(st, UpdateOptions{Component: ComponentAll}); err != nil {
		t.Fatal(err)
	}
	if st.Traefik == nil || st.Traefik.Unit != "proxy" || st.CrowdSec == nil {
		t.Fatalf("not adopted: %+v %+v", st.Traefik, st.CrowdSec)
	}
	if err := quiet().applyPin(st, UpdateOptions{Component: ComponentTraefik, Pin: "v3"}); err != nil || st.Traefik.Pin != "v3" {
		t.Fatalf("pin: %v %+v", err, st.Traefik)
	}
	docker := dockerTraefikState(t)
	if err := quiet().adoptNative(docker, UpdateOptions{Component: ComponentTraefik}); err == nil {
		t.Fatal("tm-docker with a Docker Traefik must not adopt")
	}
	if err := quiet().applyPin(docker, UpdateOptions{Component: ComponentTraefik, Pin: "v3"}); err == nil {
		t.Fatal("tm-docker with a Docker Traefik must not pin")
	}
}

func TestUpdateTraefikOnTMDockerWithNativeTraefik(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1", "v3.8.0")
	bin := "/usr/local/bin/traefik"
	f.existing[bin] = true
	version := "v3.8.0"
	f.outputs = func(line string) (string, error) {
		switch line {
		case bin + " version":
			return "Version:      " + strings.TrimPrefix(version, "v"), nil
		case "getcap " + bin:
			return "", nil
		case "systemctl is-active proxy":
			return "active", nil
		}
		return "", errors.New("unexpected " + line)
	}
	f.onRun = func(line string) error {
		if line == "mv -f "+bin+".new "+bin {
			version = "v3.9.1"
		}
		if strings.Contains(line, "docker") || strings.Contains(line, "compose") {
			t.Errorf("tm update traefik ran %q", line)
		}
		return nil
	}
	st := nativeTraefikState(t, "proxy")
	st.Traefik = &state.NativeTraefik{Binary: bin, Unit: "proxy", Adopted: true}
	if err := quiet().UpdateComponents(context.Background(), st, UpdateOptions{Component: ComponentTraefik}); err != nil {
		t.Fatal(err)
	}
	f.mustRun("cp -a --remove-destination "+bin+" "+bin+".prev", "write "+bin+".new", "mv -f "+bin+".new "+bin, "systemctl restart proxy")
	if st.TraefikVersion != "v3.9.1" {
		t.Fatalf("state version %q", st.TraefikVersion)
	}
}

func TestUpdateCrowdSecOnTMDockerWithNativeTraefik(t *testing.T) {
	f := newFakeHost(t)
	version := "v1.6.3"
	f.outputs = func(line string) (string, error) {
		switch line {
		case "cscli version":
			return "version: " + version, nil
		case "cscli lapi status":
			return "ok", nil
		}
		return "", errors.New("unexpected " + line)
	}
	f.onRun = func(line string) error {
		if strings.HasPrefix(line, "apt-get install") {
			version = "v1.6.4"
		}
		return nil
	}
	st := nativeTraefikState(t, "traefik")
	st.CrowdSec = &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}
	if err := quiet().UpdateComponents(context.Background(), st, UpdateOptions{Component: ComponentCrowdSec}); err != nil {
		t.Fatal(err)
	}
	f.mustRun("apt-get install -y --only-upgrade crowdsec", "systemctl restart crowdsec")
	for _, l := range f.ran {
		if strings.Contains(l, "apt-get install -y crowdsec") || strings.Contains(l, "install.crowdsec") {
			t.Fatalf("CrowdSec must never be installed in this layout: %q", l)
		}
	}
}

func TestUpdateOnTMDockerWithNativeTraefikPointsAtAdopt(t *testing.T) {
	newFakeHost(t)
	detectTraefik = adoptedTraefik("proxy")
	st := nativeTraefikState(t, "proxy")
	err := quiet().UpdateComponents(context.Background(), st, UpdateOptions{Component: ComponentTraefik})
	if err == nil || !strings.Contains(err.Error(), "tm update traefik --adopt") {
		t.Fatalf("got %v", err)
	}
	err = quiet().UpdateComponents(context.Background(), st, UpdateOptions{Component: ComponentCrowdSec})
	if err == nil || strings.Contains(err.Error(), "docker-compose.yml") {
		t.Fatalf("crowdsec: got %v", err)
	}
}

func TestComponentReportsOnTMDockerWithNativeTraefik(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1")
	f.outputs = func(line string) (string, error) {
		if line == "/usr/local/bin/traefik version" {
			return "Version: 3.9.1", nil
		}
		return "", errors.New("unexpected " + line)
	}
	st := nativeTraefikState(t, "proxy")
	st.Traefik = &state.NativeTraefik{Binary: "/usr/local/bin/traefik", Unit: "proxy", Adopted: true}
	if err := os.WriteFile(filepath.Join(st.Dir, "docker-compose.yml"), []byte("services:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reports := quiet().ComponentReports(context.Background(), st, false)
	if len(reports) != 1 || reports[0].Name != "Traefik" || !strings.Contains(reports[0].Source, "unit proxy") || reports[0].Installed != "v3.9.1" {
		t.Fatalf("reports %+v", reports)
	}

	st.Traefik = nil
	detectTraefik = adoptedTraefik("proxy")
	reports = quiet().ComponentReports(context.Background(), st, false)
	if len(reports) != 1 || !strings.Contains(reports[0].Note, "tm update traefik --adopt") {
		t.Fatalf("unmanaged reports %+v", reports)
	}

	docker := dockerTraefikState(t)
	detectTraefik = func(string) (*state.NativeTraefik, error) {
		t.Fatal("a Docker Traefik install must not look for a native Traefik")
		return nil, nil
	}
	if err := os.WriteFile(filepath.Join(docker.Dir, "docker-compose.yml"), []byte("services:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if reports := quiet().ComponentReports(context.Background(), docker, false); len(reports) != 0 {
		t.Fatalf("docker reports %+v", reports)
	}
}

func fakeNativeTraefikBins(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	for name, body := range map[string]string{
		"sudo":      "#!/bin/sh\n[ \"$1\" = -n ] && shift\nexec \"$@\"\n",
		"systemctl": "#!/bin/sh\necho \"systemctl $*\" >> " + log + "\n[ \"$1\" = is-active ] && echo active\nexit 0\n",
		"docker":    "#!/bin/sh\ncase \"$*\" in *\"config --services\"*) printf 'traefik-manager\\ntraefik\\n'; exit 0;; esac\necho \"docker $*\" >> " + log + "\nexit 0\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestControlOnTMDockerWithNativeTraefik(t *testing.T) {
	cases := []struct {
		name   string
		record bool
		action string
		target string
		want   []string
		err    string
	}{
		{"restart all", true, "restart", "", []string{"docker compose", "restart", "systemctl restart proxy", "systemctl restart crowdsec"}, ""},
		{"restart all without records", false, "restart", "", []string{"docker compose", "restart"}, ""},
		{"restart traefik", true, "restart", "traefik", []string{"systemctl restart proxy"}, ""},
		{"restart by unit", true, "restart", "proxy.service", []string{"systemctl restart proxy"}, ""},
		{"stop crowdsec", true, "stop", "crowdsec", []string{"systemctl stop crowdsec"}, ""},
		{"start traefik", true, "start", "traefik", []string{"systemctl start proxy"}, ""},
		{"restart the app", true, "restart", "traefik-manager", []string{"docker compose", "restart traefik-manager"}, ""},
		{"traefik not recorded", false, "restart", "traefik", nil, "tm update traefik --adopt"},
		{"crowdsec not recorded", false, "stop", "crowdsec", nil, "tm update crowdsec --adopt"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			log := fakeNativeTraefikBins(t)
			st := nativeTraefikState(t, "proxy")
			if c.record {
				st.Traefik = &state.NativeTraefik{Binary: "/usr/local/bin/traefik", Unit: "proxy", Adopted: true}
				st.CrowdSec = &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}
			}
			in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: []string{"docker", "compose"}}
			err := in.Control(context.Background(), st, c.action, c.target)
			data, _ := os.ReadFile(log)
			got := string(data)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) || got != "" {
					t.Fatalf("err %v, ran %q", err, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			last := -1
			for _, w := range c.want {
				i := strings.Index(got[max(last, 0):], w)
				if i < 0 {
					t.Fatalf("missing %q in order, ran:\n%s", w, got)
				}
				last = max(last, 0) + i + len(w)
			}
			if !c.record && strings.Contains(got, "systemctl") {
				t.Fatalf("restarted units tm does not manage:\n%s", got)
			}
			if c.target != "" && strings.HasPrefix(c.want[0], "systemctl") && strings.Contains(got, "docker") {
				t.Fatalf("a unit target ran compose:\n%s", got)
			}
		})
	}
}

func TestControlOnTMDockerWithDockerTraefikIsUnchanged(t *testing.T) {
	log := fakeNativeTraefikBins(t)
	st := dockerTraefikState(t)
	st.Traefik = &state.NativeTraefik{Binary: "/usr/local/bin/traefik", Unit: "proxy", Adopted: true}
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: []string{"docker", "compose"}}
	if err := in.Control(context.Background(), st, "restart", "traefik"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	if strings.Contains(string(data), "systemctl") || !strings.Contains(string(data), "restart traefik") {
		t.Fatalf("ran %q", data)
	}
}

func TestServicesOnTMDockerWithNativeTraefik(t *testing.T) {
	fakeNativeTraefikBins(t)
	st := nativeTraefikState(t, "proxy")
	names := func() string {
		var out []string
		for _, s := range quiet().Services(context.Background(), st) {
			out = append(out, s.Name+"="+s.Status)
		}
		return strings.Join(out, ",")
	}
	if got := names(); strings.Contains(got, "proxy.service") || strings.Contains(got, "crowdsec.service") {
		t.Fatalf("units tm does not manage listed: %s", got)
	}
	st.Traefik = &state.NativeTraefik{Binary: "/usr/local/bin/traefik", Unit: "proxy", Adopted: true}
	st.CrowdSec = &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}
	got := names()
	if !strings.Contains(got, "proxy.service=active") || !strings.Contains(got, "crowdsec.service=active") {
		t.Fatalf("status lists %s", got)
	}
}
