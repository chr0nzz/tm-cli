package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fakeUnitDirs(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	saved := unitDirs
	savedCfg := defaultStaticConfigs
	unitDirs = []string{filepath.Join(root, "etc"), filepath.Join(root, "lib")}
	defaultStaticConfigs = []string{filepath.Join(root, "traefik", "traefik.yml")}
	t.Cleanup(func() {
		unitDirs = saved
		defaultStaticConfigs = savedCfg
	})
	return root
}

func TestDetectNativeTraefikFromUnitAndStatic(t *testing.T) {
	root := fakeUnitDirs(t)
	bin := writeTemp(t, root, "bin/traefik", "binary")
	cfg := writeTemp(t, root, "conf/static.yml", "ping:\n  entryPoint: health\nentryPoints:\n  web:\n    address: \":80\"\n  health:\n    address: \"127.0.0.1:8082\"\n")
	writeTemp(t, root, "lib/traefik.service", "[Service]\nExecStart="+bin+" --configFile "+cfg+"\nRestart=always\n")
	tr, err := DetectNativeTraefik("")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Binary != bin || tr.Unit != "traefik" || tr.ConfigFile != cfg || !tr.Adopted {
		t.Fatalf("detected %+v", tr)
	}
	if tr.PingURL != "http://127.0.0.1:8082/ping" {
		t.Fatalf("ping %q", tr.PingURL)
	}
}

func TestDetectNativeTraefikDefaultsAndFlags(t *testing.T) {
	root := fakeUnitDirs(t)
	bin := writeTemp(t, root, "bin/traefik", "binary")
	writeTemp(t, root, "traefik/traefik.yml", "ping: {}\napi:\n  dashboard: true\n")
	writeTemp(t, root, "etc/traefik.service", "[Service]\nExecStart=-"+bin+"\n")
	tr, err := DetectNativeTraefik("traefik")
	if err != nil {
		t.Fatal(err)
	}
	if tr.PingURL != "http://127.0.0.1:8080/ping" {
		t.Fatalf("default traefik entrypoint expected, got %q", tr.PingURL)
	}
	writeTemp(t, root, "etc/traefik.service", "[Service]\nExecStart="+bin+" --ping=true --entrypoints.traefik.address=0.0.0.0:9000\n")
	tr, err = DetectNativeTraefik("")
	if err != nil || tr.PingURL != "http://127.0.0.1:9000/ping" {
		t.Fatalf("flags must win: %+v %v", tr, err)
	}
	writeTemp(t, root, "traefik/traefik.yml", "api: {}\n")
	writeTemp(t, root, "etc/traefik.service", "[Service]\nExecStart="+bin+"\n")
	tr, err = DetectNativeTraefik("")
	if err != nil || tr.PingURL != "" {
		t.Fatalf("no ping configured means no ping URL: %+v %v", tr, err)
	}
}

func TestDetectNativeTraefikRejects(t *testing.T) {
	root := fakeUnitDirs(t)
	if _, err := DetectNativeTraefik(""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing unit must be ErrNotFound, got %v", err)
	}
	writeTemp(t, root, "etc/traefik.service", "[Service]\nExecStart=traefik\n")
	if _, err := DetectNativeTraefik(""); err == nil {
		t.Fatal("relative binary must be refused")
	}
	writeTemp(t, root, "etc/traefik.service", "[Service]\nExecStart=/nonexistent/traefik\n")
	if _, err := DetectNativeTraefik(""); err == nil {
		t.Fatal("missing binary must be refused")
	}
	other := writeTemp(t, root, "bin/docker", "binary")
	writeTemp(t, root, "etc/traefik.service", "[Service]\nExecStart="+other+" run traefik\n")
	if _, err := DetectNativeTraefik(""); err == nil {
		t.Fatal("a unit that runs something else must be refused")
	}
}

func TestDetectNativeCrowdSec(t *testing.T) {
	root := fakeUnitDirs(t)
	if _, err := DetectNativeCrowdSec(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	writeTemp(t, root, "lib/crowdsec.service", "[Service]\nExecStart=/usr/bin/crowdsec -c /etc/crowdsec/config.yaml\n")
	c, err := DetectNativeCrowdSec()
	if err != nil || c.Unit != "crowdsec" || c.Package != "crowdsec" || !c.Adopted {
		t.Fatalf("detected %+v %v", c, err)
	}
}

func TestComponentRecordsRoundTrip(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	st := New(fullAnswers(dir), "test", "docker compose")
	st.Path = filepath.Join(dir, ".tm", "state.yml")
	st.Traefik = &NativeTraefik{Binary: "/usr/local/bin/traefik", Unit: "traefik", Pin: "v3.8", Adopted: true}
	st.CrowdSec = &NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := Load(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Traefik == nil || *got.Traefik != *st.Traefik || got.CrowdSec == nil || *got.CrowdSec != *st.CrowdSec {
		t.Fatalf("round trip lost the component records: %+v %+v", got.Traefik, got.CrowdSec)
	}
}

func TestServiceImages(t *testing.T) {
	images, err := ServiceImages([]byte("services:\n  traefik:\n    image: traefik:v3.1\n  app:\n    build: .\n"))
	if err != nil {
		t.Fatal(err)
	}
	if images["traefik"] != "traefik:v3.1" || images["app"] != "" {
		t.Fatalf("images %v", images)
	}
}

func TestDetectNativeTraefikUnitForms(t *testing.T) {
	root := fakeUnitDirs(t)
	bin := writeTemp(t, root, "bin/traefik", "binary")
	cfgMain := writeTemp(t, root, "conf/main.yml", "ping: {}\nentryPoints:\n  traefik:\n    address: \"127.0.0.1:9100\"\n")
	writeTemp(t, root, "etc/proxy.service", "[Service]\nExecStart="+bin+"\n")
	writeTemp(t, root, "etc/traefik@.service", "[Service]\nExecStart="+bin+" --configFile="+filepath.Join(root, "conf")+"/%i.yml\n")
	for name, unit := range map[string]string{"proxy": "proxy", "proxy.service": "proxy", "traefik@main": "traefik@main", "traefik@main.service": "traefik@main"} {
		tr, err := DetectNativeTraefik(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if tr.Unit != unit || tr.Binary != bin {
			t.Errorf("%s: %+v", name, tr)
		}
	}
	tr, err := DetectNativeTraefik("traefik@main")
	if err != nil || tr.ConfigFile != cfgMain || tr.PingURL != "http://127.0.0.1:9100/ping" {
		t.Fatalf("template instance: %+v %v", tr, err)
	}
	for _, bad := range []string{"traefik@", "../proxy", "a/b", ".proxy", "missing"} {
		if _, err := DetectNativeTraefik(bad); err == nil {
			t.Errorf("%q detected", bad)
		}
	}
}

func TestDetectNativeTraefikRefusesBadUnitNames(t *testing.T) {
	root := fakeUnitDirs(t)
	bin := writeTemp(t, root, "bin/traefik", "binary")
	unit := "[Service]\nExecStart=" + bin + "\n"
	writeTemp(t, root, "x.service", unit)
	writeTemp(t, root, "etc/.x.service", unit)
	writeTemp(t, root, "etc/x@.service", unit)
	writeTemp(t, root, "etc/-x.service", unit)
	for _, name := range []string{"../x", ".x", "x@", "x@.service", "-x", "@x", "a@b@c", "x.socket"} {
		tr, err := DetectNativeTraefik(name)
		if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "not a unit name") {
			t.Errorf("%s: expected a refusal, got %+v %v", name, tr, err)
		}
	}
	if tr, err := DetectNativeTraefik("x@main"); err != nil || tr.Unit != "x@main" {
		t.Fatalf("an instance of a template is a unit: %+v %v", tr, err)
	}
}

func TestDetectNativeTraefikCleansAndChecksTheBinary(t *testing.T) {
	root := fakeUnitDirs(t)
	bin := writeTemp(t, root, "bin/traefik", "binary")
	writeTemp(t, root, "etc/traefik.service", "[Service]\nExecStart="+filepath.Dir(bin)+"//traefik\n")
	tr, err := DetectNativeTraefik("")
	if err != nil || tr.Binary != bin {
		t.Fatalf("expected %s, got %+v %v", bin, tr, err)
	}
	if err := tr.Check(); err != nil {
		t.Fatalf("a detected record must load again: %v", err)
	}
	for _, dir := range []string{"b*n", "b?n", "b[i]n"} {
		odd := writeTemp(t, root, dir+"/traefik", "binary")
		writeTemp(t, root, "etc/traefik.service", "[Service]\nExecStart="+odd+"\n")
		if tr, err := DetectNativeTraefik(""); err == nil || !strings.Contains(err.Error(), "native_traefik.binary") {
			t.Errorf("%s: expected a refusal, got %+v %v", odd, tr, err)
		}
	}
}

type fakeLink struct {
	name string
	mode os.FileMode
	uid  uint32
}

func (f fakeLink) Name() string       { return f.name }
func (f fakeLink) Size() int64        { return 0 }
func (f fakeLink) Mode() os.FileMode  { return f.mode }
func (f fakeLink) ModTime() time.Time { return time.Time{} }
func (f fakeLink) IsDir() bool        { return f.mode.IsDir() }
func (f fakeLink) Sys() any           { return &syscall.Stat_t{Uid: f.uid} }

func fakeMergedUsr(t *testing.T, links map[string]fakeLink, targets map[string]string) {
	t.Helper()
	savedLstat, savedReadlink := lstat, readlink
	lstat = func(p string) (os.FileInfo, error) {
		if f, ok := links[p]; ok {
			return f, nil
		}
		return nil, os.ErrNotExist
	}
	readlink = func(p string) (string, error) {
		if s, ok := targets[p]; ok {
			return s, nil
		}
		return "", os.ErrInvalid
	}
	t.Cleanup(func() { lstat, readlink = savedLstat, savedReadlink })
}

func TestMergedUsrPath(t *testing.T) {
	root := fakeLink{mode: os.ModeSymlink | 0o777}
	fakeMergedUsr(t, map[string]fakeLink{"/bin": root, "/sbin": root}, map[string]string{"/bin": "usr/bin", "/sbin": "/usr/sbin/"})
	for in, want := range map[string]string{
		"/bin/traefik":           "/usr/bin/traefik",
		"/sbin/traefik":          "/usr/sbin/traefik",
		"/usr/local/bin/traefik": "/usr/local/bin/traefik",
		"/opt/bin/traefik":       "/opt/bin/traefik",
	} {
		if got := MergedUsrPath(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
	cases := map[string]struct {
		link   fakeLink
		target string
	}{
		"user owned link": {fakeLink{mode: os.ModeSymlink | 0o777, uid: 1000}, "usr/bin"},
		"real folder":     {fakeLink{mode: os.ModeDir | 0o755}, "usr/bin"},
		"other target":    {root, "opt/bin"},
		"crossed target":  {root, "usr/sbin"},
		"dotted target":   {root, "../usr/bin"},
	}
	for name, c := range cases {
		fakeMergedUsr(t, map[string]fakeLink{"/bin": c.link}, map[string]string{"/bin": c.target})
		if got := MergedUsrPath("/bin/traefik"); got != "/bin/traefik" {
			t.Errorf("%s: got %s, want /bin/traefik", name, got)
		}
	}
}

func TestDetectAndLoadRecordTheUsrSpelling(t *testing.T) {
	root := fakeUnitDirs(t)
	fakeMergedUsr(t, map[string]fakeLink{"/bin": {mode: os.ModeSymlink | 0o777}}, map[string]string{"/bin": "usr/bin"})
	savedExists := exists
	exists = func(p string) bool { return p == "/usr/bin/traefik" || savedExists(p) }
	t.Cleanup(func() { exists = savedExists })
	writeTemp(t, root, "etc/traefik.service", "[Service]\nExecStart=/bin/traefik\n")
	tr, err := DetectNativeTraefik("")
	if err != nil || tr.Binary != "/usr/bin/traefik" {
		t.Fatalf("expected /usr/bin/traefik, got %+v %v", tr, err)
	}
	isolate(t)
	dir := t.TempDir()
	p := writeTemp(t, dir, ".tm/state.yml", "version: 1\nmode: tm-docker\ntm_version: 1.12.0\ndir: "+dir+"\nanswers:\n  mode: tm-docker\nnative_traefik:\n  binary: /bin/traefik\n  unit: traefik\n")
	s, err := Load(p)
	if err != nil || s.Traefik == nil || s.Traefik.Binary != "/usr/bin/traefik" {
		t.Fatalf("expected the loaded record at /usr/bin/traefik, got %+v %v", s, err)
	}
}

func TestLoadKeepsTheValidPinOfAnIgnoredRecord(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	base := "version: 1\nmode: tm-docker\ntm_version: 1.12.0\ndir: " + dir + "\nanswers:\n  mode: tm-docker\nnative_traefik:\n  binary: traefik\n  unit: traefik\n"
	var warned []string
	saved := warn
	warn = func(msg string) { warned = append(warned, msg) }
	t.Cleanup(func() { warn = saved })
	for pin, want := range map[string]string{"v3.8": "v3.8", "3": "v3", "v3.8.1-rc1": "", "latest": "", "": ""} {
		warned = nil
		content := base
		if pin != "" {
			content += "  pin: '" + pin + "'\n"
		}
		p := writeTemp(t, dir, ".tm/state.yml", content)
		s, err := Load(p)
		if err != nil || s.Traefik != nil {
			t.Fatalf("%q: %+v %v", pin, s, err)
		}
		if s.TraefikPin != want {
			t.Errorf("%q: kept pin %q, want %q", pin, s.TraefikPin, want)
		}
		switch {
		case want != "" && !strings.Contains(warned[0], "pin "+want+" kept"):
			t.Errorf("%q: warning %q", pin, warned)
		case want == "" && pin != "" && !strings.Contains(warned[0], "pin dropped"):
			t.Errorf("%q: warning %q", pin, warned)
		case pin == "" && strings.Contains(warned[0], "pin"):
			t.Errorf("%q: warning %q", pin, warned)
		}
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
		if s, err = Load(s.Path); err != nil || s.TraefikPin != want {
			t.Fatalf("%q: the kept pin must survive a save: %+v %v", pin, s, err)
		}
		tr := &NativeTraefik{Binary: "/usr/bin/traefik", Unit: "traefik"}
		s.AdoptTraefik(tr)
		if tr.Pin != want || s.TraefikPin != "" || s.Traefik != tr {
			t.Errorf("%q: adopted %+v, left %q", pin, tr, s.TraefikPin)
		}
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
		again, err := Load(s.Path)
		if err != nil || again.Traefik == nil || again.Traefik.Pin != want || again.TraefikPin != "" {
			t.Errorf("%q: reloaded %+v %v", pin, again, err)
		}
	}
}
