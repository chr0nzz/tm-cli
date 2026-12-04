package installer

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/ghrelease"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

type fakeHost struct {
	t        *testing.T
	ran      []string
	outputs  func(args string) (string, error)
	onRun    func(args string) error
	written  map[string][]byte
	existing map[string]bool
	ctxAware bool
}

func contextDone(cmd *exec.Cmd) error {
	probe := *cmd
	probe.Err = nil
	probe.Path = "/nonexistent/tm-test-probe"
	probe.Stdin, probe.Stdout, probe.Stderr = nil, nil, nil
	if err := probe.Start(); errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

func cmdline(cmd *exec.Cmd) string {
	args := cmd.Args
	if len(args) > 0 && args[0] == "sudo" {
		args = args[1:]
	}
	return strings.Join(args, " ")
}

func newFakeHost(t *testing.T) *fakeHost {
	t.Helper()
	f := &fakeHost{t: t, written: map[string][]byte{}, existing: map[string]bool{}}
	saved := []any{runCmd, outputCmd, hasCommand, pathExists, writeBinary, hostArch, packageManager, latestRelease, lineRelease, fetchTraefik, detectTraefik, detectCrowdSec, traefikReadyTimeout, traefikSettle, crowdsecReadyTimeout, checkRootOnly, isRoot}
	runCmd = func(cmd *exec.Cmd) error {
		line := cmdline(cmd)
		if f.ctxAware {
			if err := contextDone(cmd); err != nil {
				f.ran = append(f.ran, "cancelled "+line)
				return err
			}
		}
		f.ran = append(f.ran, line)
		if f.onRun != nil {
			return f.onRun(line)
		}
		return nil
	}
	outputCmd = func(cmd *exec.Cmd) (string, error) {
		line := cmdline(cmd)
		if f.outputs != nil {
			return f.outputs(line)
		}
		return "", errors.New("no output for " + line)
	}
	hasCommand = func(name string) bool { return name == "getcap" || name == "cscli" }
	pathExists = func(p string) bool { return f.existing[p] }
	writeBinary = func(p string, data []byte, mode os.FileMode) error {
		f.written[p] = data
		f.ran = append(f.ran, "write "+p)
		return nil
	}
	hostArch = func() (string, error) { return "amd64", nil }
	packageManager = func() (string, error) { return "apt-get", nil }
	fetchTraefik = func(ctx context.Context, version, arch string) ([]byte, error) {
		return []byte("traefik " + version + " " + arch), nil
	}
	detectTraefik = func(string) (*state.NativeTraefik, error) { return nil, state.ErrNotFound }
	detectCrowdSec = func() (*state.NativeCrowdSec, error) { return nil, state.ErrNotFound }
	checkRootOnly = func(string, bool) error { return nil }
	isRoot = func() bool { return false }
	traefikReadyTimeout = 200 * time.Millisecond
	traefikSettle = 0
	crowdsecReadyTimeout = 0
	t.Cleanup(func() {
		runCmd = saved[0].(func(*exec.Cmd) error)
		outputCmd = saved[1].(func(*exec.Cmd) (string, error))
		hasCommand = saved[2].(func(string) bool)
		pathExists = saved[3].(func(string) bool)
		writeBinary = saved[4].(func(string, []byte, os.FileMode) error)
		hostArch = saved[5].(func() (string, error))
		packageManager = saved[6].(func() (string, error))
		latestRelease = saved[7].(func(context.Context, string) (string, error))
		lineRelease = saved[8].(func(context.Context, string, ghrelease.Version) (string, error))
		fetchTraefik = saved[9].(func(context.Context, string, string) ([]byte, error))
		detectTraefik = saved[10].(func(string) (*state.NativeTraefik, error))
		detectCrowdSec = saved[11].(func() (*state.NativeCrowdSec, error))
		traefikReadyTimeout = saved[12].(time.Duration)
		traefikSettle = saved[13].(time.Duration)
		crowdsecReadyTimeout = saved[14].(time.Duration)
		checkRootOnly = saved[15].(func(string, bool) error)
		isRoot = saved[16].(func() bool)
	})
	return f
}

func releases(latest string, tags ...string) {
	latestRelease = func(context.Context, string) (string, error) { return latest, nil }
	lineRelease = func(_ context.Context, _ string, line ghrelease.Version) (string, error) {
		if tag, ok := ghrelease.NewestInLine(tags, line); ok {
			return tag, nil
		}
		return "", errors.New("no release in line")
	}
}

func (f *fakeHost) index(want string) int {
	for i, l := range f.ran {
		if l == want {
			return i
		}
	}
	return -1
}

func (f *fakeHost) mustRun(want ...string) {
	f.t.Helper()
	last := -1
	for _, w := range want {
		i := f.index(w)
		if i < 0 {
			f.t.Fatalf("expected %q to run, ran:\n%s", w, strings.Join(f.ran, "\n"))
		}
		if i < last {
			f.t.Fatalf("expected %q after the previous step, ran:\n%s", w, strings.Join(f.ran, "\n"))
		}
		last = i
	}
}

func agentBinaryState(t *testing.T) *state.State {
	t.Helper()
	a := answers.Defaults(answers.ModeAgentBinary)
	a.Finalize()
	return state.New(a, "test", "")
}

func TestPlanTraefik(t *testing.T) {
	newFakeHost(t)
	tags := []string{"v4.0.0", "v3.9.1", "v3.9.0", "v3.8.2", "v3.8.0", "v3.10.0-rc1", "v2.11.20"}
	cases := []struct {
		name, latest, current, pin string
		major                      bool
		target, held               string
		upToDate                   bool
	}{
		{"patch in major", "v3.9.1", "v3.8.0", "", false, "v3.9.1", "", false},
		{"already newest", "v3.9.1", "v3.9.1", "", false, "v3.9.1", "", true},
		{"new major held", "v4.0.0", "v3.8.0", "", false, "v3.9.1", "v4.0.0", false},
		{"new major allowed", "v4.0.0", "v3.8.0", "", true, "v4.0.0", "", false},
		{"pin minor line", "v4.0.0", "v3.8.0", "v3.8", false, "v3.8.2", "", false},
		{"pin exact older", "v4.0.0", "v3.9.1", "v3.8.0", false, "v3.8.0", "", false},
		{"pin matches", "v4.0.0", "v3.8.2", "v3.8", false, "v3.8.2", "", true},
		{"unknown current allowed with --major", "v4.0.0", "", "", true, "v4.0.0", "", false},
		{"unknown current with a pin", "v4.0.0", "", "v3.8", false, "v3.8.2", "", false},
		{"newer than latest", "v3.9.1", "v3.10.0", "", false, "v3.9.1", "", true},
	}
	for _, c := range cases {
		releases(c.latest, tags...)
		p, err := planTraefik(context.Background(), c.current, c.pin, c.major)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if p.Target != c.target || p.Held != c.held || p.UpToDate != c.upToDate {
			t.Errorf("%s: got target %s held %q upToDate %v, want %s %q %v", c.name, p.Target, p.Held, p.UpToDate, c.target, c.held, c.upToDate)
		}
	}
}

func TestPlanTraefikRefusesAnUnknownVersion(t *testing.T) {
	f := newFakeHost(t)
	releases("v4.0.0", "v4.0.0", "v3.9.1")
	if _, err := planTraefik(context.Background(), "", "", false); !errors.Is(err, errTraefikUnknown) {
		t.Fatalf("want a refusal, got %v", err)
	}
	f.outputs = func(string) (string, error) { return "", errors.New("no version") }
	bin := "/usr/local/bin/traefik"
	f.existing[bin] = true
	st := agentBinaryState(t)
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	err := in.UpdateTraefikBinary(context.Background(), st, &state.NativeTraefik{Binary: bin, Unit: "traefik", Adopted: true}, false)
	if !errors.Is(err, errTraefikUnknown) || !strings.Contains(err.Error(), "--major") {
		t.Fatalf("want a refusal naming --major, got %v", err)
	}
	if len(f.ran) != 0 {
		t.Fatalf("nothing may run, ran %v", f.ran)
	}
}

func pingServer(healthy *atomic.Bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if healthy.Load() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
}

func TestUpdateTraefikBinaryReplacesAtomicallyAndKeepsCaps(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1", "v3.8.0")
	var healthy atomic.Bool
	healthy.Store(true)
	srv := pingServer(&healthy)
	defer srv.Close()
	bin := "/usr/local/bin/traefik"
	f.existing[bin] = true
	version := "v3.8.0"
	f.outputs = func(line string) (string, error) {
		switch line {
		case bin + " version":
			return "Version:      " + strings.TrimPrefix(version, "v") + "\nCodename: x", nil
		case "getcap " + bin:
			return bin + " cap_net_bind_service=ep", nil
		}
		return "", errors.New("unexpected " + line)
	}
	f.onRun = func(line string) error {
		if line == "mv -f "+bin+".new "+bin {
			version = "v3.9.1"
		}
		return nil
	}
	st := agentBinaryState(t)
	tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", PingURL: srv.URL + "/ping", Adopted: true}
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	if err := in.UpdateTraefikBinary(context.Background(), st, tr, false); err != nil {
		t.Fatal(err)
	}
	f.mustRun(
		"cp -a --remove-destination "+bin+" "+bin+".prev",
		"write "+bin+".new",
		"chown --reference="+bin+".prev "+bin+".new",
		"setcap cap_net_bind_service=ep "+bin+".new",
		"mv -f "+bin+".new "+bin,
		"systemctl restart traefik",
	)
	if string(f.written[bin+".new"]) != "traefik v3.9.1 amd64" {
		t.Fatalf("wrong payload %q", f.written[bin+".new"])
	}
	if st.TraefikVersion != "v3.9.1" {
		t.Fatalf("state version %q", st.TraefikVersion)
	}
}

func TestUpdateTraefikBinaryRollsBackWhenPingFails(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1", "v3.8.0")
	var healthy atomic.Bool
	healthy.Store(true)
	srv := pingServer(&healthy)
	defer srv.Close()
	bin := "/usr/local/bin/traefik"
	f.existing[bin] = true
	version := "v3.8.0"
	restarts := 0
	f.outputs = func(line string) (string, error) {
		if line == bin+" version" {
			return "Version: " + version, nil
		}
		return "", errors.New("no caps")
	}
	f.onRun = func(line string) error {
		switch line {
		case "mv -f " + bin + ".new " + bin:
			if restarts == 0 {
				version = "v3.9.1"
			} else {
				version = "v3.8.0"
			}
		case "systemctl restart traefik":
			restarts++
			healthy.Store(restarts > 1)
		}
		return nil
	}
	st := agentBinaryState(t)
	tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", PingURL: srv.URL + "/ping", Adopted: true}
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	err := in.UpdateTraefikBinary(context.Background(), st, tr, false)
	if err == nil || !strings.Contains(err.Error(), "previous binary was restored") {
		t.Fatalf("expected a rollback error, got %v", err)
	}
	f.mustRun(
		"mv -f "+bin+".new "+bin,
		"systemctl restart traefik",
		"cp -a --remove-destination "+bin+".prev "+bin+".new",
	)
	if restarts != 2 || version != "v3.8.0" {
		t.Fatalf("restarts %d, version %s", restarts, version)
	}
	if st.TraefikVersion == "v3.9.1" {
		t.Fatal("state must not record the rolled back version")
	}
}

func TestUpdateTraefikBinaryWithoutPingChecksTheUnit(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1")
	bin := "/opt/traefik/traefik"
	f.existing[bin] = true
	version := "v3.8.0"
	active := "failed"
	f.outputs = func(line string) (string, error) {
		switch line {
		case bin + " version":
			return "Version: " + version, nil
		case "systemctl is-active proxy":
			return active, nil
		}
		return "", errors.New("unexpected")
	}
	f.onRun = func(line string) error {
		if line == "mv -f "+bin+".new "+bin {
			version = "v3.9.1"
		}
		if line == "systemctl restart proxy" {
			active = "active"
		}
		return nil
	}
	st := agentBinaryState(t)
	tr := &state.NativeTraefik{Binary: bin, Unit: "proxy", Adopted: true}
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	if err := in.UpdateTraefikBinary(context.Background(), st, tr, false); err != nil {
		t.Fatal(err)
	}
	f.mustRun("systemctl restart proxy")
	if f.index("setcap") >= 0 {
		t.Fatal("no caps were read, none should be set")
	}
}

func TestUpdateTraefikBinaryUpToDateDoesNothing(t *testing.T) {
	f := newFakeHost(t)
	releases("v4.0.0", "v4.0.0", "v3.9.1")
	bin := "/usr/local/bin/traefik"
	f.outputs = func(line string) (string, error) { return "Version: 3.9.1", nil }
	st := agentBinaryState(t)
	var out bytes.Buffer
	in := &Installer{UI: ui.NewPlain(&out)}
	if err := in.UpdateTraefikBinary(context.Background(), st, &state.NativeTraefik{Binary: bin, Unit: "traefik", Adopted: true}, false); err != nil {
		t.Fatal(err)
	}
	if len(f.ran) != 0 {
		t.Fatalf("nothing should run, ran %v", f.ran)
	}
	if !strings.Contains(out.String(), "--major") {
		t.Fatalf("the held major should be mentioned: %s", out.String())
	}
}

func TestFullNativeTraefikDefaultsToTheAPIPing(t *testing.T) {
	a := answers.Defaults(answers.ModeFullNative)
	a.Network.TraefikAPIPort = "8081"
	st := state.New(a, "test", "")
	tr := traefikRecord(st)
	if tr == nil || tr.Binary != answers.TraefikBinaryPath || tr.Unit != traefikUnit {
		t.Fatalf("full-native must manage its own Traefik: %+v", tr)
	}
	if got := traefikPing(st, tr); got != "http://127.0.0.1:8081/ping" {
		t.Fatalf("ping %s", got)
	}
	if traefikRecord(agentBinaryState(t)) != nil {
		t.Fatal("agent-binary has no Traefik until it is adopted")
	}
	st = state.New(a, "test", "")
	st.TraefikPin = "v3.8"
	if tr := traefikRecord(st); tr.Pin != "v3.8" || st.TraefikPin != "" {
		t.Fatalf("full-native must keep the saved pin: %+v %q", tr, st.TraefikPin)
	}
}

func TestUpdateCrowdSecPackageApt(t *testing.T) {
	f := newFakeHost(t)
	version := "v1.6.3"
	f.outputs = func(line string) (string, error) {
		switch line {
		case "cscli version":
			return "version: " + version + "-debian-pragmatic-amd64-abc\nCodename: alphaga", nil
		case "cscli lapi status":
			return "You can successfully interact with Local API (LAPI)", nil
		}
		return "", errors.New("unexpected " + line)
	}
	f.onRun = func(line string) error {
		if strings.HasPrefix(line, "apt-get install") {
			version = "v1.6.4"
		}
		return nil
	}
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	if err := in.UpdateCrowdSecPackage(context.Background(), &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec"}, true); err != nil {
		t.Fatal(err)
	}
	f.mustRun(
		"apt-get update -qq",
		"apt-get install -y --only-upgrade crowdsec",
		"systemctl restart crowdsec",
		"cscli hub update",
		"cscli hub upgrade",
	)
	if f.index("systemctl reload crowdsec") >= 0 {
		t.Fatal("a restart already loads the hub, no reload needed")
	}
}

func TestUpdateCrowdSecPackageFailsWhenLAPIIsDown(t *testing.T) {
	f := newFakeHost(t)
	f.outputs = func(line string) (string, error) {
		if line == "cscli version" {
			return "version: v1.6.4", nil
		}
		return "", errors.New("lapi down")
	}
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	err := in.UpdateCrowdSecPackage(context.Background(), &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec"}, false)
	if err == nil || !strings.Contains(err.Error(), "lapi status") {
		t.Fatalf("expected the LAPI check to fail, got %v", err)
	}
	if f.index("systemctl restart crowdsec") >= 0 {
		t.Fatal("an unchanged version needs no restart")
	}
}

func TestUpdateCrowdSecPackagePacmanRefusesAPartialUpgrade(t *testing.T) {
	f := newFakeHost(t)
	packageManager = func() (string, error) { return "pacman", nil }
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	err := in.UpdateCrowdSecPackage(context.Background(), &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec"}, false)
	if !errors.Is(err, host.ErrPartialUpgrade) || !strings.Contains(err.Error(), "pacman -Syu") {
		t.Fatalf("expected the partial upgrade error, got %v", err)
	}
	if len(f.ran) != 0 {
		t.Fatalf("nothing should run, ran %v", f.ran)
	}
}

func TestAdoptNativeRecordsTraefikAndCrowdSec(t *testing.T) {
	newFakeHost(t)
	detectTraefik = func(string) (*state.NativeTraefik, error) {
		return &state.NativeTraefik{Binary: "/usr/local/bin/traefik", Unit: "traefik", PingURL: "http://127.0.0.1:8080/ping", Adopted: true}, nil
	}
	detectCrowdSec = func() (*state.NativeCrowdSec, error) {
		return &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}, nil
	}
	st := agentBinaryState(t)
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	if err := in.adoptNative(st, UpdateOptions{Component: ComponentAll}); err != nil {
		t.Fatal(err)
	}
	if st.Traefik == nil || st.Traefik.Binary != "/usr/local/bin/traefik" || !st.Traefik.Adopted {
		t.Fatalf("traefik not adopted: %+v", st.Traefik)
	}
	if st.CrowdSec == nil || st.CrowdSec.Package != "crowdsec" {
		t.Fatalf("crowdsec not adopted: %+v", st.CrowdSec)
	}
}

func TestAdoptRefusesDocker(t *testing.T) {
	newFakeHost(t)
	a := answers.Defaults(answers.ModeFull)
	st := state.New(a, "test", "docker compose")
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	if err := in.adoptNative(st, UpdateOptions{Component: ComponentTraefik}); err == nil {
		t.Fatal("docker installs cannot adopt")
	}
}

func TestUnmanagedTraefikPointsAtAdopt(t *testing.T) {
	newFakeHost(t)
	detectTraefik = func(string) (*state.NativeTraefik, error) {
		return &state.NativeTraefik{Binary: "/usr/local/bin/traefik", Unit: "traefik"}, nil
	}
	st := agentBinaryState(t)
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	err := in.UpdateComponents(context.Background(), st, UpdateOptions{Component: ComponentTraefik})
	if err == nil || !strings.Contains(err.Error(), "--adopt") {
		t.Fatalf("expected a hint to adopt, got %v", err)
	}
}

func TestApplyPin(t *testing.T) {
	newFakeHost(t)
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	a := answers.Defaults(answers.ModeFullNative)
	st := state.New(a, "test", "")
	if err := in.applyPin(st, UpdateOptions{Component: ComponentAll, Pin: "v3.8"}); err == nil {
		t.Fatal("a pin needs the traefik component")
	}
	if err := in.applyPin(st, UpdateOptions{Component: ComponentTraefik, Pin: "latest"}); err == nil {
		t.Fatal("latest is not a pin")
	}
	if err := in.applyPin(st, UpdateOptions{Component: ComponentTraefik, Pin: "3.8"}); err != nil {
		t.Fatal(err)
	}
	if st.Traefik == nil || st.Traefik.Pin != "v3.8" {
		t.Fatalf("pin not stored: %+v", st.Traefik)
	}
	if err := in.applyPin(st, UpdateOptions{Component: ComponentTraefik, Unpin: true}); err != nil || st.Traefik.Pin != "" {
		t.Fatalf("unpin failed: %v %+v", err, st.Traefik)
	}
	if err := in.applyPin(agentBinaryState(t), UpdateOptions{Component: ComponentTraefik, Pin: "v3"}); err == nil {
		t.Fatal("an unmanaged Traefik cannot be pinned")
	}
}

func TestDockerImagePins(t *testing.T) {
	images := map[string]string{
		"proxy":           "traefik:v3.1",
		"traefik-manager": "ghcr.io/chr0nzz/traefik-manager:latest",
		"cs":              "docker.io/crowdsecurity/crowdsec:latest",
	}
	if svc, img := composeService(images, "traefik"); svc != "proxy" || pinnedTag(img) != "v3.1" {
		t.Fatalf("traefik service %s %s", svc, img)
	}
	if svc, img := composeService(images, "crowdsec"); svc != "cs" || pinnedTag(img) != "" {
		t.Fatalf("crowdsec service %s %s", svc, img)
	}
	for img, want := range map[string]string{
		"traefik":                 "",
		"traefik:${TRAEFIK_TAG}":  "",
		"traefik@sha256:abc":      "sha256:abc",
		"registry:5000/traefik":   "",
		"registry:5000/traefik:3": "3",
	} {
		if got := pinnedTag(img); got != want {
			t.Errorf("pinnedTag(%q) = %q, want %q", img, got, want)
		}
	}
}

func TestCrowdSecReportFromAptPolicy(t *testing.T) {
	f := newFakeHost(t)
	f.outputs = func(line string) (string, error) {
		switch line {
		case "cscli version":
			return "version: v1.6.3-debian", nil
		case "apt-cache policy crowdsec":
			return "crowdsec:\n  Installed: 1.6.3\n  Candidate: 1.6.4\n  Version table:", nil
		}
		return "", errors.New("unexpected")
	}
	r := crowdsecReport(context.Background(), &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec"}, "")
	if r.Installed != "v1.6.3" || r.Latest != "1.6.4" || !r.Available {
		t.Fatalf("report %+v", r)
	}
}

func TestUpdateTraefikBinaryRollsBackAfterAnInterrupt(t *testing.T) {
	for _, at := range []string{"swap", "health"} {
		t.Run(at, func(t *testing.T) {
			f := newFakeHost(t)
			f.ctxAware = true
			traefikReadyTimeout = 5 * time.Second
			releases("v3.9.1", "v3.9.1", "v3.8.0")
			var healthy atomic.Bool
			healthy.Store(true)
			srv := pingServer(&healthy)
			defer srv.Close()
			bin := "/usr/local/bin/traefik"
			f.existing[bin] = true
			version := "v3.8.0"
			restarts := 0
			restoring := false
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.outputs = func(line string) (string, error) {
				if line == bin+" version" {
					return "Version: " + version, nil
				}
				return "", errors.New("no caps")
			}
			f.onRun = func(line string) error {
				switch line {
				case "cp -a --remove-destination " + bin + ".prev " + bin + ".new":
					restoring = true
				case "mv -f " + bin + ".new " + bin:
					if !restoring {
						version = "v3.9.1"
						if at == "swap" {
							cancel()
						}
					} else {
						version = "v3.8.0"
					}
				case "systemctl restart traefik":
					restarts++
					healthy.Store(version == "v3.8.0")
					if at == "health" && restarts == 1 {
						go func() {
							time.Sleep(50 * time.Millisecond)
							cancel()
						}()
					}
				}
				return nil
			}
			st := agentBinaryState(t)
			tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", PingURL: srv.URL + "/ping", Adopted: true}
			in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
			err := in.UpdateTraefikBinary(ctx, st, tr, false)
			if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "previous binary was restored") {
				t.Fatalf("expected a restored binary and the interruption, got %v\nran:\n%s", err, strings.Join(f.ran, "\n"))
			}
			want := []string{"cp -a --remove-destination " + bin + ".prev " + bin + ".new", "mv -f " + bin + ".new " + bin, "systemctl restart traefik"}
			if got := f.ran[len(f.ran)-3:]; strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("rollback steps missing, ran:\n%s", strings.Join(f.ran, "\n"))
			}
			if version != "v3.8.0" {
				t.Fatalf("the previous binary must be back, have %s", version)
			}
			if st.TraefikVersion == "v3.9.1" {
				t.Fatal("state must not record the interrupted version")
			}
		})
	}
}

func TestAdoptedTraefikHealthCheckFollowsThePing(t *testing.T) {
	cases := []struct {
		name     string
		detected string
		found    bool
		stored   string
		other    bool
	}{
		{"ping moved", "live", true, "dead", false},
		{"ping turned off", "", true, "dead", false},
		{"unit gone from detection", "", false, "dead", false},
		{"unit runs another binary", "dead", true, "live", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeHost(t)
			releases("v3.9.1", "v3.9.1", "v3.8.0")
			var healthy atomic.Bool
			healthy.Store(true)
			live := pingServer(&healthy)
			defer live.Close()
			dead := appPort(t, 0)
			urls := map[string]string{"live": live.URL + "/ping", "dead": "http://127.0.0.1:" + dead + "/ping", "": ""}
			bin := "/usr/local/bin/traefik"
			f.existing[bin] = true
			version := "v3.8.0"
			f.outputs = func(line string) (string, error) {
				switch line {
				case bin + " version":
					return "Version: " + version, nil
				case "systemctl is-active traefik":
					return "active", nil
				}
				return "", errors.New("unexpected " + line)
			}
			f.onRun = func(line string) error {
				if line == "mv -f "+bin+".new "+bin {
					version = "v3.9.1"
				}
				return nil
			}
			detectTraefik = func(string) (*state.NativeTraefik, error) {
				if !c.found {
					return nil, state.ErrNotFound
				}
				found := bin
				if c.other {
					found = "/opt/other/traefik"
				}
				return &state.NativeTraefik{Binary: found, Unit: "traefik", PingURL: urls[c.detected], Adopted: true}, nil
			}
			st := agentBinaryState(t)
			tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", PingURL: urls[c.stored], Adopted: true}
			in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
			if err := in.UpdateTraefikBinary(context.Background(), st, tr, false); err != nil {
				t.Fatalf("update rolled back: %v", err)
			}
			if f.index("cp -a --remove-destination "+bin+".prev "+bin+".new") >= 0 {
				t.Fatal("rolled back")
			}
			want := urls[c.stored]
			if c.found && !c.other {
				want = urls[c.detected]
			}
			if tr.PingURL != want {
				t.Fatalf("stored ping %q, want %q", tr.PingURL, want)
			}
		})
	}
}

func TestAgentUpdateNeverMovesBackwards(t *testing.T) {
	cases := []struct {
		name, running, latest string
		force                 bool
		installs, fails       string
	}{
		{"newer release", "1.16.0", "v1.16.1", false, "v1.16.1", ""},
		{"same release", "1.16.1", "v1.16.1", false, "", ""},
		{"older release", "1.17.0", "v1.16.1", false, "", ""},
		{"unknown version", "", "v1.16.1", false, "", "does not report its version"},
		{"forced", "1.17.0", "v1.16.1", true, "v1.16.1", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeHost(t)
			releases(c.latest)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if c.running == "" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = w.Write([]byte(`{"ok":true,"version":"` + c.running + `"}`))
			}))
			defer srv.Close()
			saved, savedU := downloadAsset, downloadAssetUnverified
			t.Cleanup(func() { downloadAsset, downloadAssetUnverified = saved, savedU })
			installed := ""
			downloadAsset = func(_ context.Context, repo, version, asset, dest string, _ os.FileMode) error {
				installed = version
				return nil
			}
			st := agentBinaryState(t)
			st.Answers.Agent.Port = strings.TrimPrefix(srv.URL[strings.LastIndex(srv.URL, ":"):], ":")
			in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Force: c.force}
			updated, err := in.updateAgentBinary(context.Background(), st)
			if c.fails != "" {
				if err == nil || !strings.Contains(err.Error(), c.fails) {
					t.Fatalf("want %q, got %v", c.fails, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if installed != c.installs || updated != (c.installs != "") {
				t.Fatalf("installed %q updated %v, want %q", installed, updated, c.installs)
			}
			if restarted := f.index("systemctl restart tma") >= 0; restarted != (c.installs != "") {
				t.Fatalf("restart %v, ran %v", restarted, f.ran)
			}
		})
	}
}

func TestCrowdSecReportOnlyOffersNewerPackages(t *testing.T) {
	cases := []struct {
		installed, candidate string
		available            bool
		latest               string
	}{
		{"1.6.3", "1.6.4", true, "1.6.4"},
		{"1.6.4", "1.6.4", false, "1.6.4"},
		{"1.6.10", "1.6.9", false, ""},
		{"1.6.4-1", "1.6.4-1~bpo12+1", false, ""},
		{"1.6.4~rc1", "1.6.4", true, "1.6.4"},
		{"1:1.6.0", "1.7.0", false, ""},
		{"1.6.4-1", "1.6.4-2", true, "1.6.4-2"},
	}
	for _, c := range cases {
		f := newFakeHost(t)
		f.outputs = func(line string) (string, error) {
			if line == "apt-cache policy crowdsec" {
				return "crowdsec:\n  Installed: " + c.installed + "\n  Candidate: " + c.candidate + "\n", nil
			}
			return "version: v1.6.4", nil
		}
		r := crowdsecReport(context.Background(), &state.NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec"}, "")
		if r.Available != c.available || r.Latest != c.latest {
			t.Errorf("%s -> %s: available %v latest %q, want %v %q", c.installed, c.candidate, r.Available, r.Latest, c.available, c.latest)
		}
	}
}

func TestReplaceTraefikRefusesFoldersOthersCanChange(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1", "v3.8.0")
	bin := "/opt/traefik/traefik"
	f.existing[bin] = true
	f.outputs = func(line string) (string, error) {
		if line == bin+" version" {
			return "Version: 3.8.0", nil
		}
		return "", errors.New("unexpected " + line)
	}
	var checked []string
	checkRootOnly = func(p string, dir bool) error {
		checked = append(checked, p)
		if p == "/opt/traefik" {
			return errors.New(p + " can be changed by users other than root")
		}
		return nil
	}
	st := agentBinaryState(t)
	tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", Adopted: true}
	err := quiet().UpdateTraefikBinary(context.Background(), st, tr, false)
	if err == nil || !strings.Contains(err.Error(), "root alone") {
		t.Fatalf("expected a refusal, got %v", err)
	}
	if len(f.ran) != 0 || len(f.written) != 0 {
		t.Fatalf("nothing may change, ran %v", f.ran)
	}
	checked = nil
	checkRootOnly = func(p string, dir bool) error {
		checked = append(checked, p)
		return nil
	}
	f.onRun = func(line string) error { return errors.New("stop") }
	_ = quiet().UpdateTraefikBinary(context.Background(), st, tr, false)
	want := "/opt/traefik /opt / " + bin
	if strings.Join(checked[:4], " ") != want {
		t.Fatalf("checked %v, want %s first", checked, want)
	}
}

func TestReplaceTraefikRefusesAPackagedBinary(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1", "v3.8.0")
	bin := "/usr/bin/traefik"
	f.existing[bin] = true
	hasCommand = func(name string) bool { return name == "dpkg" || name == "getcap" }
	f.outputs = func(line string) (string, error) {
		switch line {
		case bin + " version":
			return "Version: 3.8.0", nil
		case "dpkg -S " + bin:
			return "traefik: " + bin, nil
		}
		return "", errors.New("unexpected " + line)
	}
	st := agentBinaryState(t)
	tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", Adopted: true}
	err := quiet().UpdateTraefikBinary(context.Background(), st, tr, false)
	if err == nil || !strings.Contains(err.Error(), "traefik package: update it with the package manager") {
		t.Fatalf("expected a package refusal, got %v", err)
	}
	if len(f.ran) != 0 || len(f.written) != 0 {
		t.Fatalf("nothing may change, ran %v", f.ran)
	}
	f.outputs = func(line string) (string, error) {
		switch line {
		case bin + " version":
			return "Version: 3.8.0", nil
		case "dpkg -S " + bin:
			return "traefik-doc: " + bin + "-docs", nil
		}
		return "", errors.New("unexpected " + line)
	}
	if owner := packageOwner(context.Background(), bin); owner != "" {
		t.Fatalf("a near match is not an owner: %q", owner)
	}
}

func TestReplaceTraefikDoesNotWriteThroughPlantedLinks(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1", "v3.8.0")
	dir := t.TempDir()
	bin := filepath.Join(dir, "traefik")
	prevVictim, nextVictim := filepath.Join(dir, "victim-prev"), filepath.Join(dir, "victim-next")
	for p, body := range map[string]string{bin: "old", prevVictim: "keep", nextVictim: "keep"} {
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(prevVictim, bin+".prev"); err != nil {
		t.Fatal(err)
	}
	f.existing[bin] = true
	version := "v3.8.0"
	restarts := 0
	f.outputs = func(line string) (string, error) {
		switch line {
		case bin + " version":
			return "Version: " + version, nil
		case "systemctl is-active traefik":
			if restarts > 1 {
				return "active", nil
			}
			return "failed", nil
		}
		return "", errors.New("no caps")
	}
	runCmd = func(cmd *exec.Cmd) error {
		line := cmdline(cmd)
		f.ran = append(f.ran, line)
		args := strings.Fields(line)
		switch {
		case args[0] == "cp":
			if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
				return errors.New(string(out))
			}
		case line == "mv -f "+bin+".new "+bin:
			if restarts > 0 {
				version = "v3.8.0"
				return nil
			}
			version = "v3.9.1"
			if err := os.Symlink(nextVictim, bin+".new"); err != nil {
				return err
			}
		case line == "systemctl restart traefik":
			restarts++
		}
		return nil
	}
	st := agentBinaryState(t)
	tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", Adopted: true}
	err := quiet().UpdateTraefikBinary(context.Background(), st, tr, false)
	if err == nil || !strings.Contains(err.Error(), "previous binary was restored") {
		t.Fatalf("expected a rollback, got %v", err)
	}
	for _, v := range []string{prevVictim, nextVictim} {
		if got, _ := os.ReadFile(v); string(got) != "keep" {
			t.Fatalf("%s was written through a link: %q", v, got)
		}
	}
	for _, p := range []string{bin + ".prev", bin + ".new"} {
		fi, err := os.Lstat(p)
		if err == nil && fi.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s is still a link", p)
		}
		if err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("%s must be a plain copy: %v %v", p, fi, err)
		}
	}
}

func TestUpdatesRefuseBadComponentRecords(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1")
	st := agentBinaryState(t)
	for _, tr := range []*state.NativeTraefik{{Binary: "/bin/sh", Unit: "traefik"}, {Binary: "/usr/bin/traefik", Unit: "-x"}} {
		if err := quiet().UpdateTraefikBinary(context.Background(), st, tr, false); err == nil {
			t.Fatalf("%+v: expected a refusal", tr)
		}
	}
	if err := quiet().UpdateCrowdSecPackage(context.Background(), &state.NativeCrowdSec{Unit: "crowdsec", Package: "-oDpkg::x"}, false); err == nil {
		t.Fatal("expected a refusal for a bad package")
	}
	if len(f.ran) != 0 || len(f.written) != 0 {
		t.Fatalf("nothing may run, ran %v", f.ran)
	}
}

func TestTraefikPingOnlyUsesLoopback(t *testing.T) {
	st := agentBinaryState(t)
	cases := map[string]bool{
		"http://127.0.0.1:8080/ping":           true,
		"http://127.8.9.10:8080/ping":          true,
		"http://[::1]:8080/ping":               true,
		"http://localhost:8080/ping":           true,
		"https://LOCALHOST:8443/ping":          true,
		"http://192.168.1.5:8080/ping":         false,
		"http://10.0.0.1:8080/ping":            false,
		"http://example.com:8080/ping":         false,
		"http://127.0.0.1.example.com:80/ping": false,
		"http://u:p@127.0.0.1:8080/ping":       false,
		"http://[::ffff:10.0.0.1]:8080/ping":   false,
		"http://0.0.0.0:8080/ping":             false,
		"file:///etc/passwd":                   false,
		"gopher://127.0.0.1:70/":               false,
		"http://127.0.0.1/ping":                false,
	}
	for raw, keep := range cases {
		got := traefikPing(st, &state.NativeTraefik{Binary: "/usr/bin/traefik", Unit: "traefik", PingURL: raw, Adopted: true})
		if keep && got != raw || !keep && got != "" {
			t.Errorf("%s: got %q", raw, got)
		}
	}
}

func TestUpdateTraefikWithARemotePingChecksTheUnit(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1")
	bin := "/opt/traefik/traefik"
	f.existing[bin] = true
	version := "v3.8.0"
	active := 0
	f.outputs = func(line string) (string, error) {
		switch line {
		case bin + " version":
			return "Version: " + version, nil
		case "systemctl is-active traefik":
			active++
			return "active", nil
		}
		return "", errors.New("unexpected")
	}
	f.onRun = func(line string) error {
		if line == "mv -f "+bin+".new "+bin {
			version = "v3.9.1"
		}
		return nil
	}
	st := agentBinaryState(t)
	tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", PingURL: "http://192.0.2.1:8080/ping", Adopted: true}
	if err := quiet().UpdateTraefikBinary(context.Background(), st, tr, false); err != nil {
		t.Fatal(err)
	}
	if active == 0 {
		t.Fatal("a ping URL off this host must fall back to the unit check")
	}
}

func TestTraefikVersionIsNeverRunFromABinaryOthersCanChange(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1", "v3.8.0")
	bin := "/opt/traefik/traefik"
	f.existing[bin] = true
	var asked []string
	f.outputs = func(line string) (string, error) {
		asked = append(asked, line)
		if line == bin+" version" {
			return "Version: 3.8.0", nil
		}
		return "", errors.New("unexpected " + line)
	}
	for _, bad := range []string{bin, "/opt/traefik"} {
		checkRootOnly = func(p string, dir bool) error {
			if p == bad {
				return errors.New(p + " belongs to bob, not root")
			}
			return nil
		}
		asked = nil
		st := agentBinaryState(t)
		tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", Adopted: true}
		if err := quiet().UpdateTraefikBinary(context.Background(), st, tr, false); err == nil || !strings.Contains(err.Error(), "root alone") {
			t.Fatalf("%s: expected a refusal, got %v", bad, err)
		}
		isRoot = func() bool { return true }
		st.Traefik = tr
		reports := quiet().ComponentReports(context.Background(), st, false)
		st.Traefik = nil
		detectTraefik = func(string) (*state.NativeTraefik, error) { return tr, nil }
		reports = append(reports, quiet().ComponentReports(context.Background(), st, false)...)
		detectTraefik = func(string) (*state.NativeTraefik, error) { return nil, state.ErrNotFound }
		isRoot = func() bool { return false }
		for _, line := range asked {
			if line == bin+" version" {
				t.Fatalf("%s: tm ran %s", bad, line)
			}
		}
		if len(reports) != 2 || reports[0].Installed != traefikNotRootOwned || reports[1].Installed != traefikNotRootOwned {
			t.Fatalf("%s: reports %+v", bad, reports)
		}
	}
	checkRootOnly = func(string, bool) error { return nil }
	isRoot = func() bool { return true }
	st := agentBinaryState(t)
	st.Traefik = &state.NativeTraefik{Binary: bin, Unit: "traefik", Adopted: true}
	if r := quiet().ComponentReports(context.Background(), st, false); len(r) != 1 || r[0].Installed != "v3.8.0" {
		t.Fatalf("a root-only binary must report its version: %+v", r)
	}
}

func TestUpdateTraefikBinaryChecksTheRecordFirst(t *testing.T) {
	f := newFakeHost(t)
	releases("v3.9.1", "v3.9.1")
	checked := 0
	checkRootOnly = func(string, bool) error { checked++; return nil }
	asked := 0
	f.outputs = func(string) (string, error) { asked++; return "", errors.New("no") }
	for _, tr := range []*state.NativeTraefik{{Binary: "/opt/t*/traefik", Unit: "traefik"}, {Binary: "/opt//traefik", Unit: "traefik"}, {Binary: "/opt/traefik/traefik", Unit: "-x"}} {
		if err := quiet().UpdateTraefikBinary(context.Background(), agentBinaryState(t), tr, false); err == nil {
			t.Fatalf("%+v: expected a refusal", tr)
		}
	}
	if checked != 0 || asked != 0 || len(f.ran) != 0 {
		t.Fatalf("nothing may be looked at before the record is checked: %d checks, %d commands, ran %v", checked, asked, f.ran)
	}
}

func TestCheckTraefikBinaryRefusesTheFileItself(t *testing.T) {
	f := newFakeHost(t)
	bin := "/opt/traefik/traefik"
	f.existing[bin] = true
	checkRootOnly = func(p string, dir bool) error {
		if p == bin && !dir {
			return errors.New(p + " can be changed by users other than root")
		}
		return nil
	}
	if err := checkTraefikBinary(context.Background(), bin); err == nil || !strings.Contains(err.Error(), "root alone") {
		t.Fatalf("expected a refusal, got %v", err)
	}
}

func TestPackageOwnerSkipsDiversionsAndChecksBothSpellings(t *testing.T) {
	newFakeHost(t)
	hasCommand = func(name string) bool { return name == "dpkg" }
	var out map[string]string
	outputCmd = func(cmd *exec.Cmd) (string, error) {
		if v, ok := out[cmdline(cmd)]; ok {
			return v, nil
		}
		return "", errors.New("dpkg-query: no path found")
	}
	ctx := context.Background()
	out = map[string]string{"dpkg -S /usr/bin/traefik": "diversion by local from: /usr/bin/traefik\ndiversion by local to: /usr/bin/traefik.real"}
	if got := packageOwner(ctx, "/usr/bin/traefik"); got != "" {
		t.Fatalf("a diversion is not a package: %q", got)
	}
	out["dpkg -S /usr/bin/traefik"] += "\ntraefik: /usr/bin/traefik"
	if got := packageOwner(ctx, "/usr/bin/traefik"); got != "traefik" {
		t.Fatalf("got %q", got)
	}
	for bin, other := range map[string]string{"/usr/bin/traefik": "/bin/traefik", "/bin/traefik": "/usr/bin/traefik", "/usr/sbin/traefik": "/sbin/traefik", "/sbin/traefik": "/usr/sbin/traefik"} {
		out = map[string]string{"dpkg -S " + other: "traefik: " + other}
		if got := packageOwner(ctx, bin); got != "traefik" {
			t.Errorf("%s: the package lists %s, got %q", bin, other, got)
		}
	}
	out = map[string]string{"dpkg -S /usr/bin/traefik": "traefik: /usr/bin/traefik"}
	if got := packageOwner(ctx, "/opt/bin/traefik"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestRollbackChecksFoldersAndTheKeptCopy(t *testing.T) {
	bin := "/opt/traefik/traefik"
	for _, bad := range []string{"/opt/traefik", bin + ".prev"} {
		f := newFakeHost(t)
		checkRootOnly = func(p string, dir bool) error {
			if p == bad {
				return errors.New(p + " can be changed by users other than root")
			}
			return nil
		}
		st := agentBinaryState(t)
		tr := &state.NativeTraefik{Binary: bin, Unit: "traefik", Adopted: true}
		err := quiet().rollbackTraefik(context.Background(), st, tr, "v3.9.1", "", true, errors.New("down"))
		if err == nil || !strings.Contains(err.Error(), "not healthy") || !strings.Contains(err.Error(), bad) {
			t.Fatalf("%s: expected a refusal naming it, got %v", bad, err)
		}
		if len(f.ran) != 0 {
			t.Fatalf("%s: nothing may be restored, ran %v", bad, f.ran)
		}
	}
}

func TestAdoptedHealthCheckNeverProbesAnotherHost(t *testing.T) {
	newFakeHost(t)
	remote := "http://192.0.2.1:8080/ping"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, moved := range []bool{false, true} {
		stored := remote
		if moved {
			stored = "http://127.0.0.1:1/ping"
			detectTraefik = func(string) (*state.NativeTraefik, error) {
				return &state.NativeTraefik{Binary: "/opt/traefik/traefik", Unit: "traefik", PingURL: remote, Adopted: true}, nil
			}
		}
		var out bytes.Buffer
		tr := &state.NativeTraefik{Binary: "/opt/traefik/traefik", Unit: "traefik", PingURL: stored, Adopted: true}
		got := (&Installer{UI: ui.NewPlain(&out)}).healthCheckFor(ctx, tr)
		if got != tr || got.PingURL != remote {
			t.Fatalf("moved=%v: a ping off this host is never probed, got %+v", moved, got)
		}
		if strings.Contains(out.String(), "does not answer") || strings.Contains(out.String(), "tm uses that") {
			t.Fatalf("moved=%v: output %q", moved, out.String())
		}
		if moved && !strings.Contains(out.String(), "not on this host, so tm checks that traefik stays active instead") {
			t.Fatalf("expected the unit check message, got %q", out.String())
		}
	}
}
