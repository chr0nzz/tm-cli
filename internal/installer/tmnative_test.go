package installer

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

type nativeTraefikHost struct {
	paths   map[string]pathInfo
	created []string
	chowned []string
}

func newNativeTraefikHost(t *testing.T) (*nativeTraefikHost, *answers.Answers) {
	t.Helper()
	h := &nativeTraefikHost{paths: map[string]pathInfo{}}
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = t.TempDir()
	a.Hosts.Manager = "manager.example.test"
	a.Config = answers.Config{Layout: answers.LayoutDirectory, Dir: "/srv/tm-test-dynamic"}
	a.Mounts = answers.Mounts{}
	a.Mounts.StaticConfig = true
	a.Mounts.StaticConfigPath = "/srv/tm-test-traefik.yml"
	a.Restart = answers.Restart{Method: answers.RestartPoisonPill, TraefikSystemd: true, TraefikService: "traefik", SignalFile: "/srv/tm-test-signals/restart.sig"}
	a.Access.Port = "5955"
	a.Finalize()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	tm := testAccounts["traefik-manager"]
	origStat, origChown, origLookup, origOwner, origOwn, origAcct := statPath, chownPath, lookupNativeUser, ownerOf, createOwned, host.LookupAccount
	t.Cleanup(func() {
		statPath, chownPath, lookupNativeUser, ownerOf, createOwned, host.LookupAccount = origStat, origChown, origLookup, origOwner, origOwn, origAcct
	})
	statPath = func(p string) (pathInfo, error) {
		if info, ok := h.paths[p]; ok {
			return info, nil
		}
		return pathInfo{}, fs.ErrNotExist
	}
	chownPath = func(_ context.Context, p string, acct host.Account) error {
		h.chowned = append(h.chowned, p+" "+acct.Name)
		return nil
	}
	lookupNativeUser = func() (host.Account, error) { return tm, nil }
	host.LookupAccount = func(name string) (host.Account, error) {
		if acct, ok := testAccounts[name]; ok {
			return acct, nil
		}
		return host.Account{}, errors.New("unknown user " + name)
	}
	ownerOf = func(p string) (uint32, error) {
		if info, ok := h.paths[p]; ok {
			return info.UID, nil
		}
		return 0, os.ErrNotExist
	}
	createOwned = func(_ context.Context, p string, acct host.Account) error {
		h.created = append(h.created, p+" "+acct.Name)
		return nil
	}
	return h, a
}

func TestPrepareNativeTraefikCreatesMissingDirsForTheServiceUser(t *testing.T) {
	h, a := newNativeTraefikHost(t)
	in := quiet()
	created, err := in.prepareNativeTraefik(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/srv/tm-test-dynamic traefik-manager", "/srv/tm-test-signals traefik-manager"}
	if strings.Join(h.created, ",") != strings.Join(want, ",") {
		t.Fatalf("created %v, want %v", h.created, want)
	}
	if len(created) != 2 || created[0] != filepath.Join(a.Dir, "config") || created[1] != filepath.Join(a.Dir, "backups") {
		t.Fatalf("config and backups must be handed over once created: %v", created)
	}
	if in.serviceUser != nativeUser || !in.serviceOwned(a, "/srv/tm-test-dynamic/"+render.NativeRouteFile) {
		t.Fatal("the route file must be written as the service user")
	}
	if err := in.ownCreated(context.Background(), created); err != nil {
		t.Fatal(err)
	}
	if len(h.chowned) != 2 || !strings.HasSuffix(h.chowned[0], "/config traefik-manager") {
		t.Fatalf("chowned %v", h.chowned)
	}
}

func TestPrepareNativeTraefikRefusesForeignDirs(t *testing.T) {
	cases := []struct {
		name string
		path func(a *answers.Answers) string
		info pathInfo
	}{
		{"dynamic dir of root", func(a *answers.Answers) string { return a.Config.Dir }, pathInfo{UID: 0, GID: 0, Perm: 0o755, Dir: true}},
		{"signal dir of another user", func(a *answers.Answers) string { return "/srv/tm-test-signals" }, pathInfo{UID: 60001, GID: 60001, Perm: 0o755, Dir: true}},
		{"symlinked dynamic dir", func(a *answers.Answers) string { return a.Config.Dir }, pathInfo{UID: 60003, GID: 60003, Perm: 0o777, Link: true}},
		{"existing config dir of root", func(a *answers.Answers) string { return filepath.Join(a.Dir, "config") }, pathInfo{UID: 0, GID: 0, Perm: 0o755, Dir: true}},
	}
	for _, c := range cases {
		h, a := newNativeTraefikHost(t)
		h.paths[c.path(a)] = c.info
		_, err := quiet().prepareNativeTraefik(context.Background(), a)
		if err == nil || !strings.Contains(err.Error(), "cannot write to it") {
			t.Errorf("%s: got %v", c.name, err)
		}
		if len(h.chowned) > 0 || len(h.created) > 1 {
			t.Errorf("%s: touched %v %v", c.name, h.chowned, h.created)
		}
	}
}

func TestPrepareNativeTraefikAcceptsGroupWritableDirs(t *testing.T) {
	h, a := newNativeTraefikHost(t)
	h.paths[a.Config.Dir] = pathInfo{UID: 0, GID: 60003, Perm: 0o775, Dir: true}
	h.paths["/srv/tm-test-signals"] = pathInfo{UID: 60003, GID: 60003, Perm: 0o700, Dir: true}
	if _, err := quiet().prepareNativeTraefik(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if len(h.created) != 0 || len(h.chowned) != 0 {
		t.Fatalf("existing dirs must be left alone: %v %v", h.created, h.chowned)
	}
}

func TestPrepareNativeTraefikRefusesSystemDirs(t *testing.T) {
	_, a := newNativeTraefikHost(t)
	a.Restart.SignalFile = "/etc/restart.sig"
	_, err := quiet().prepareNativeTraefik(context.Background(), a)
	if err == nil || !strings.Contains(err.Error(), "system directory") {
		t.Fatalf("got %v", err)
	}
}

func TestPrepareNativeTraefikWarnsAboutUnreadableFiles(t *testing.T) {
	h, a := newNativeTraefikHost(t)
	h.paths[a.Mounts.StaticConfigPath] = pathInfo{UID: 0, GID: 0, Perm: 0o644}
	var buf bytes.Buffer
	in := &Installer{UI: ui.NewPlain(&buf)}
	if _, err := in.prepareNativeTraefik(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "cannot save the static config") {
		t.Fatalf("no warning:\n%s", buf.String())
	}
}

func TestNativeTraefikInputNeverRoot(t *testing.T) {
	_, a := newNativeTraefikHost(t)
	lookupNativeUser = func() (host.Account, error) { return host.Account{Name: nativeUser}, nil }
	if _, _, err := quiet().nativeTraefikInput(context.Background(), a, true); err == nil {
		t.Fatal("a uid 0 service user must be refused")
	}
	lookupNativeUser = func() (host.Account, error) { return host.Account{}, errors.New("unknown user") }
	user, _, err := quiet().nativeTraefikInput(context.Background(), a, true)
	if err != nil || user != dryRunContainerUser {
		t.Fatalf("dry run without the user: %q %v", user, err)
	}
	lookupNativeUser = func() (host.Account, error) { return testAccounts["traefik-manager"], nil }
	user, _, err = quiet().nativeTraefikInput(context.Background(), a, false)
	if err != nil || user != "60003:60003" {
		t.Fatalf("got %q %v", user, err)
	}
}

func TestParseStatAndAllows(t *testing.T) {
	info, err := parseStat("60003 60003 750 directory\n")
	if err != nil || !info.Dir || info.Perm != 0o750 {
		t.Fatalf("%+v %v", info, err)
	}
	if !writableDir(info, 60003, 1) || writableDir(info, 60001, 60003) || writableDir(info, 60001, 60001) {
		t.Fatal("permission bits misread")
	}
	if _, err := parseStat("x y z"); err == nil {
		t.Fatal("bad stat output accepted")
	}
}

func TestNativeTraefikDoctorChecks(t *testing.T) {
	h, a := newNativeTraefikHost(t)
	h.paths[a.Config.Dir] = pathInfo{UID: 60003, GID: 60003, Perm: 0o755, Dir: true}
	h.paths["/srv/tm-test-signals"] = pathInfo{UID: 0, GID: 0, Perm: 0o755, Dir: true}
	origInspect, origDial := inspectTMContainer, dialable
	t.Cleanup(func() { inspectTMContainer, dialable = origInspect, origDial })
	inspected := 0
	inspectTMContainer = func(context.Context) (tmInspect, error) {
		inspected++
		return parseTMContainer("\"host\"\n{}\n[\"GUNICORN_BIND=127.0.0.1:5955\",\"A=b\"]\n\"60003:60003\"\n")
	}
	dialable = func(string) bool { return false }
	results := map[string]bool{}
	for _, c := range nativeTraefikChecks(a) {
		ok, _ := c.Run(context.Background())
		results[c.Name] = ok
	}
	if inspected != 1 {
		t.Fatalf("docker inspect ran %d times", inspected)
	}
	want := map[string]bool{
		"no published ports, host network":             true,
		"traefik manager listens on 127.0.0.1 only":    true,
		"dynamic config dir writable by the container": true,
		"signal dir writable by the container":         false,
	}
	for name, ok := range want {
		if results[name] != ok {
			t.Errorf("%s: got %v, want %v", name, results[name], ok)
		}
	}

	inspectTMContainer = func(context.Context) (tmInspect, error) {
		return parseTMContainer("\"traefik-manager-net\"\n{\"5000/tcp\":[{\"HostIp\":\"\",\"HostPort\":\"5955\"}]}\n[\"GUNICORN_BIND=0.0.0.0:5955\"]\n\"\"\n")
	}
	dialable = func(string) bool { return true }
	for _, c := range nativeTraefikChecks(a) {
		ok, detail := c.Run(context.Background())
		if ok && c.Name != "traefik api answers" && c.Name != "restart watcher watches the signal file" {
			t.Errorf("%s passed on a bridge container with published ports: %s", c.Name, detail)
		}
	}
}

func TestNativeTraefikStatusAndHealth(t *testing.T) {
	_, a := newNativeTraefikHost(t)
	urls := nativeTraefikURLs(a)
	if len(urls) != 2 || urls[0][1] != "https://manager.example.test" || urls[1][1] != "http://127.0.0.1:5955" {
		t.Fatalf("urls %v", urls)
	}
}

func TestRemoveNativeRouteOnlyWhenUnchanged(t *testing.T) {
	_, a := newNativeTraefikHost(t)
	a.Config.Dir = t.TempDir()
	route := filepath.Join(a.Config.Dir, render.NativeRouteFile)
	content := []byte("http: {}\n")
	for _, edited := range []bool{false, true} {
		if err := os.WriteFile(route, content, 0o644); err != nil {
			t.Fatal(err)
		}
		st := state.New(a, "test", "docker compose")
		st.OwnedFiles = map[string]string{route: state.Hash(content)}
		if edited {
			if err := os.WriteFile(route, []byte("http: {routers: {}}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		quiet().removeNativeRoute(st)
		if _, err := os.Stat(route); (err == nil) != edited {
			t.Errorf("edited=%v: route present=%v", edited, err == nil)
		}
	}
}
