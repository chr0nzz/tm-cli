package state

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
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
