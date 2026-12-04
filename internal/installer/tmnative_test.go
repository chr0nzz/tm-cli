package installer

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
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
	h.paths[a.Mounts.StaticConfigPath] = pathInfo{UID: 60003, GID: 60003, Perm: 0o644, Regular: true}
	tm := testAccounts["traefik-manager"]
	origStat, origChown, origLookup, origOwner, origOwn, origAcct, origIP := statPath, chownPath, lookupNativeUser, ownerOf, createOwned, host.LookupAccount, primaryIP
	t.Cleanup(func() {
		statPath, chownPath, lookupNativeUser, ownerOf, createOwned, host.LookupAccount, primaryIP = origStat, origChown, origLookup, origOwner, origOwn, origAcct, origIP
	})
	primaryIP = func() string { return "192.0.2.10" }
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
		{"symlinked dynamic dir", func(a *answers.Answers) string { return a.Config.Dir }, pathInfo{UID: 60003, GID: 60003, Perm: 0o770, Dir: true, Link: true}},
		{"symlinked signal dir", func(a *answers.Answers) string { return "/srv/tm-test-signals" }, pathInfo{UID: 60003, GID: 60003, Perm: 0o770, Dir: true, Link: true}},
		{"symlinked config dir", func(a *answers.Answers) string { return filepath.Join(a.Dir, "config") }, pathInfo{UID: 60003, GID: 60003, Perm: 0o770, Dir: true, Link: true}},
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

func TestPrepareNativeTraefikRefusesDirsWritableByOthers(t *testing.T) {
	cases := []struct {
		name string
		path func(a *answers.Answers) string
	}{
		{"dynamic dir", func(a *answers.Answers) string { return a.Config.Dir }},
		{"signal dir", func(a *answers.Answers) string { return "/srv/tm-test-signals" }},
		{"config dir", func(a *answers.Answers) string { return filepath.Join(a.Dir, "config") }},
	}
	for _, c := range cases {
		for _, perm := range []fs.FileMode{0o777, 0o773, 0o702} {
			h, a := newNativeTraefikHost(t)
			h.paths[c.path(a)] = pathInfo{UID: 60003, GID: 60003, Perm: perm, Dir: true}
			_, err := quiet().prepareNativeTraefik(context.Background(), a)
			if err == nil || !strings.Contains(err.Error(), "every user on this host can write to it") || !strings.Contains(err.Error(), "chmod o-w") {
				t.Errorf("%s %o: got %v", c.name, perm, err)
			}
			if len(h.chowned) > 0 || len(h.created) > 0 {
				t.Errorf("%s %o: touched %v %v", c.name, perm, h.chowned, h.created)
			}
		}
	}
}

func TestPrepareNativeTraefikLeavesExistingConfigOwner(t *testing.T) {
	h, a := newNativeTraefikHost(t)
	config := filepath.Join(a.Dir, "config")
	h.paths[config] = pathInfo{UID: 0, GID: 60003, Perm: 0o775, Dir: true}
	created, err := quiet().prepareNativeTraefik(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if err := quiet().ownCreated(context.Background(), created); err != nil {
		t.Fatal(err)
	}
	for _, c := range h.chowned {
		if strings.HasPrefix(c, config+" ") {
			t.Fatalf("the existing group-writable config dir was chowned: %v", h.chowned)
		}
	}
	if len(h.chowned) != 1 || !strings.HasPrefix(h.chowned[0], filepath.Join(a.Dir, "backups")+" ") {
		t.Fatalf("only the new backups dir must change owner: %v", h.chowned)
	}
}

func TestChownPathDoesNotFollowLinks(t *testing.T) {
	var cmds []*exec.Cmd
	prev := runCmd
	t.Cleanup(func() { runCmd = prev })
	runCmd = func(cmd *exec.Cmd) error {
		cmds = append(cmds, cmd)
		return nil
	}
	if err := chownPath(context.Background(), "/srv/tm-test-dynamic", testAccounts["traefik-manager"]); err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 1 {
		t.Fatalf("ran %d commands", len(cmds))
	}
	want := []string{"chown", "-h", "--", "60003:60003", "/srv/tm-test-dynamic"}
	args := cmds[0].Args
	if len(args) < len(want) || strings.Join(args[len(args)-len(want):], " ") != strings.Join(want, " ") {
		t.Fatalf("args %q, want them to end with %q", args, want)
	}
	if filepath.Base(args[0]) != "chown" && filepath.Base(args[0]) != "sudo" {
		t.Fatalf("unexpected command %q", args[0])
	}
}

func TestPrepareNativeTraefikRefusesMissingFiles(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(h *nativeTraefikHost, a *answers.Answers)
		field string
		what  string
	}{
		{"missing static config", func(h *nativeTraefikHost, a *answers.Answers) { delete(h.paths, a.Mounts.StaticConfigPath) }, "mounts.static_config_path", "does not exist"},
		{"static config dir", func(h *nativeTraefikHost, a *answers.Answers) {
			h.paths[a.Mounts.StaticConfigPath] = pathInfo{Perm: 0o755, Dir: true}
		}, "mounts.static_config_path", "is not a regular file"},
		{"static config link", func(h *nativeTraefikHost, a *answers.Answers) {
			h.paths[a.Mounts.StaticConfigPath] = pathInfo{Perm: 0o777, Link: true}
		}, "mounts.static_config_path", "is a symbolic link"},
		{"missing acme.json", func(h *nativeTraefikHost, a *answers.Answers) {
			a.Mounts.Certs, a.Mounts.AcmePath = true, "/srv/tm-test-acme.json"
		}, "mounts.acme_path", "does not exist"},
		{"missing access log", func(h *nativeTraefikHost, a *answers.Answers) {
			a.Mounts.AccessLogs, a.Mounts.AccessLogPath = true, "/srv/tm-test-access.log"
		}, "mounts.access_log_path", "does not exist"},
	}
	for _, c := range cases {
		h, a := newNativeTraefikHost(t)
		c.edit(h, a)
		_, err := quiet().prepareNativeTraefik(context.Background(), a)
		if err == nil || !strings.Contains(err.Error(), c.field) || !strings.Contains(err.Error(), c.what) {
			t.Errorf("%s: got %v", c.name, err)
		}
		if len(h.created) > 0 || len(h.chowned) > 0 {
			t.Errorf("%s: touched %v %v", c.name, h.created, h.chowned)
		}

		h, a = newNativeTraefikHost(t)
		c.edit(h, a)
		var buf bytes.Buffer
		if _, _, err := (&Installer{UI: ui.NewPlain(&buf)}).nativeTraefikInput(context.Background(), a, true); err != nil {
			t.Errorf("%s: the dry run must warn, got %v", c.name, err)
		}
		if !strings.Contains(buf.String(), c.field) {
			t.Errorf("%s: the dry run did not warn:\n%s", c.name, buf.String())
		}
	}
	h, a := newNativeTraefikHost(t)
	a.Mounts.Certs, a.Mounts.AcmePath = true, "/srv/tm-test-acme.json"
	a.Mounts.AccessLogs, a.Mounts.AccessLogPath = true, "/srv/tm-test-access.log"
	h.paths[a.Mounts.AcmePath] = pathInfo{Perm: 0o600, Regular: true}
	h.paths[a.Mounts.AccessLogPath] = pathInfo{Perm: 0o644, Regular: true}
	if _, err := quiet().prepareNativeTraefik(context.Background(), a); err != nil {
		t.Fatal(err)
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

func TestPrepareNativeTraefikRefusesStaticConfigTheContainerCannotWrite(t *testing.T) {
	for _, info := range []pathInfo{
		{UID: 0, GID: 0, Perm: 0o644, Regular: true},
		{UID: 0, GID: 60003, Perm: 0o644, Regular: true},
		{UID: 60003, GID: 60003, Perm: 0o444, Regular: true},
		{UID: 0, GID: 0, Perm: 0o664, Regular: true},
	} {
		h, a := newNativeTraefikHost(t)
		h.paths[a.Mounts.StaticConfigPath] = info
		_, err := quiet().prepareNativeTraefik(context.Background(), a)
		if err == nil || !strings.Contains(err.Error(), "mounts.static_config_path /srv/tm-test-traefik.yml cannot be written") {
			t.Errorf("%+v: got %v", info, err)
			continue
		}
		want := "sudo chgrp traefik-manager /srv/tm-test-traefik.yml && sudo chmod g+rw /srv/tm-test-traefik.yml"
		if info.UID == 60003 {
			want = "sudo chmod u+rw /srv/tm-test-traefik.yml"
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: no exact fix %q in %v", info, want, err)
		}
		if len(h.created) > 0 || len(h.chowned) > 0 {
			t.Errorf("%+v: touched %v %v", info, h.created, h.chowned)
		}

		h, a = newNativeTraefikHost(t)
		h.paths[a.Mounts.StaticConfigPath] = info
		var buf bytes.Buffer
		if _, _, err := (&Installer{UI: ui.NewPlain(&buf)}).nativeTraefikInput(context.Background(), a, true); err != nil {
			t.Errorf("%+v: the dry run must warn, got %v", info, err)
		}
		if !strings.Contains(buf.String(), "the install refuses this") || !strings.Contains(buf.String(), want) {
			t.Errorf("%+v: the dry run did not warn:\n%s", info, buf.String())
		}
	}
}

func TestPrepareNativeTraefikAcceptsStaticConfigTheContainerCanWrite(t *testing.T) {
	for _, info := range []pathInfo{
		{UID: 0, GID: 60003, Perm: 0o664, Regular: true},
		{UID: 60003, GID: 0, Perm: 0o600, Regular: true},
	} {
		h, a := newNativeTraefikHost(t)
		h.paths[a.Mounts.StaticConfigPath] = info
		var buf bytes.Buffer
		if _, err := (&Installer{UI: ui.NewPlain(&buf)}).prepareNativeTraefik(context.Background(), a); err != nil {
			t.Errorf("%+v: %v", info, err)
		}
		if strings.Contains(buf.String(), "static_config_path") {
			t.Errorf("%+v: unexpected warning:\n%s", info, buf.String())
		}
		for _, c := range h.chowned {
			if strings.HasPrefix(c, a.Mounts.StaticConfigPath) {
				t.Errorf("the static config changed owner: %v", h.chowned)
			}
		}
	}
}

func TestPrepareNativeTraefikWarnsAboutUnreadableCertsAndLogs(t *testing.T) {
	h, a := newNativeTraefikHost(t)
	a.Mounts.Certs, a.Mounts.AcmePath = true, "/srv/tm-test-acme.json"
	a.Mounts.AccessLogs, a.Mounts.AccessLogPath = true, "/srv/tm-test-access.log"
	h.paths[a.Mounts.AcmePath] = pathInfo{UID: 0, GID: 0, Perm: 0o600, Regular: true}
	h.paths[a.Mounts.AccessLogPath] = pathInfo{UID: 0, GID: 0, Perm: 0o640, Regular: true}
	var buf bytes.Buffer
	if _, err := (&Installer{UI: ui.NewPlain(&buf)}).prepareNativeTraefik(context.Background(), a); err != nil {
		t.Fatalf("unreadable certs and logs must only warn: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"mounts.acme_path /srv/tm-test-acme.json cannot be read",
		"to stay mode 600",
		"mounts.access_log_path /srv/tm-test-access.log cannot be read",
		"sudo chgrp traefik-manager /srv/tm-test-access.log && sudo chmod g+r /srv/tm-test-access.log",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	h, a = newNativeTraefikHost(t)
	a.Mounts.Certs, a.Mounts.AcmePath = true, "/srv/tm-test-acme.json"
	a.Mounts.AccessLogs, a.Mounts.AccessLogPath = true, "/srv/tm-test-access.log"
	h.paths[a.Mounts.AcmePath] = pathInfo{UID: 60003, GID: 0, Perm: 0o600, Regular: true}
	h.paths[a.Mounts.AccessLogPath] = pathInfo{UID: 0, GID: 60003, Perm: 0o640, Regular: true}
	buf.Reset()
	if _, err := (&Installer{UI: ui.NewPlain(&buf)}).prepareNativeTraefik(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "cannot be read") {
		t.Fatalf("readable files warned:\n%s", buf.String())
	}
}

func TestNativeTraefikDoctorChecksFileAccess(t *testing.T) {
	h, a := newNativeTraefikHost(t)
	a.Mounts.AccessLogs, a.Mounts.AccessLogPath = true, "/srv/tm-test-access.log"
	origInspect := inspectTMContainer
	t.Cleanup(func() { inspectTMContainer = origInspect })
	inspectTMContainer = func(context.Context) (tmInspect, error) {
		return parseTMContainer("\"host\"\n{}\n[\"GUNICORN_BIND=127.0.0.1:5955\"]\n\"60003:60003\"\n")
	}
	run := func() map[string]Check {
		out := map[string]Check{}
		for _, c := range nativeTraefikChecks(a) {
			out[c.Name] = c
		}
		return out
	}
	h.paths[a.Mounts.StaticConfigPath] = pathInfo{UID: 0, GID: 0, Perm: 0o644, Regular: true}
	h.paths[a.Mounts.AccessLogPath] = pathInfo{UID: 0, GID: 0, Perm: 0o600, Regular: true}
	checks := run()
	static, ok := checks["static config writable by the container"]
	if !ok || static.Soft {
		t.Fatalf("the static config check must be a hard check: %+v", static)
	}
	if ok, detail := static.Run(context.Background()); ok || !strings.Contains(detail, "not writable by 60003:60003") {
		t.Fatalf("got %v %s", ok, detail)
	}
	if !strings.Contains(static.Advice, "sudo chgrp traefik-manager /srv/tm-test-traefik.yml && sudo chmod g+rw /srv/tm-test-traefik.yml") {
		t.Fatalf("advice %q", static.Advice)
	}
	log := checks["access log readable by the container"]
	if !log.Soft {
		t.Fatal("the access log check must be soft")
	}
	if ok, _ := log.Run(context.Background()); ok {
		t.Fatal("an unreadable access log passed")
	}
	h.paths[a.Mounts.StaticConfigPath] = pathInfo{UID: 0, GID: 60003, Perm: 0o664, Regular: true}
	h.paths[a.Mounts.AccessLogPath] = pathInfo{UID: 0, GID: 60003, Perm: 0o640, Regular: true}
	checks = run()
	for _, name := range []string{"static config writable by the container", "access log readable by the container"} {
		if ok, detail := checks[name].Run(context.Background()); !ok {
			t.Errorf("%s: %s", name, detail)
		}
	}
	h.paths[a.Mounts.StaticConfigPath] = pathInfo{UID: 60003, GID: 60003, Perm: 0o777, Link: true}
	if ok, _ := run()["static config writable by the container"].Run(context.Background()); ok {
		t.Fatal("a symbolic link passed")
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
	info, err := parseStat("60003 60003 41e8\n")
	if err != nil || !info.Dir || info.Perm != 0o750 {
		t.Fatalf("%+v %v", info, err)
	}
	for out, regular := range map[string]bool{"0 0 81a4": true, "0 0 8180": true, "0 0 a1ff": false, "0 0 41ed": false, "0 0 11b6": false, "0 0 c1ed": false} {
		if got, err := parseStat(out); err != nil || got.Regular != regular {
			t.Errorf("%q: %+v %v", out, got, err)
		}
	}
	if writableDir(pathInfo{UID: 60003, GID: 60003, Perm: 0o777, Dir: true}, 60003, 60003) {
		t.Fatal("a directory every user can write must not count as writable")
	}
	if !writableDir(info, 60003, 1) || writableDir(info, 60001, 60003) || writableDir(info, 60001, 60001) {
		t.Fatal("permission bits misread")
	}
	if _, err := parseStat("x y z"); err == nil {
		t.Fatal("bad stat output accepted")
	}
	for _, out := range []string{"0 0 755 directory", "0 0 644 Normale Datei", "0 0 755 r\u00e9pertoire", "0 0", "0 0 zz"} {
		if _, err := parseStat(out); err == nil {
			t.Errorf("%q accepted", out)
		}
	}
	link, err := parseStat("0 0 a1ff")
	if err != nil || !link.Link || link.Dir || link.Regular || link.Perm != 0o777 {
		t.Fatalf("symlink misread: %+v %v", link, err)
	}
	dir, err := parseStat("0 0 43fd")
	if err != nil || !dir.Dir || dir.Perm != 0o775 {
		t.Fatalf("sticky directory misread: %+v %v", dir, err)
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

func TestNativeTraefikDoctorFlagsExposure(t *testing.T) {
	_, a := newNativeTraefikHost(t)
	origInspect, origDial := inspectTMContainer, dialable
	t.Cleanup(func() { inspectTMContainer, dialable = origInspect, origDial })
	run := func(name, inspect string, dial func(string) bool) (bool, string) {
		inspectTMContainer = func(context.Context) (tmInspect, error) { return parseTMContainer(inspect) }
		dialable = dial
		for _, c := range nativeTraefikChecks(a) {
			if c.Name == name {
				return c.Run(context.Background())
			}
		}
		t.Fatalf("no check %q", name)
		return false, ""
	}
	clean := "\"host\"\n{}\n[\"GUNICORN_BIND=127.0.0.1:5955\"]\n\"60003:60003\"\n"
	published := "\"host\"\n{\"5000/tcp\":[{\"HostIp\":\"\",\"HostPort\":\"5955\"}]}\n[\"GUNICORN_BIND=127.0.0.1:5955\"]\n\"60003:60003\"\n"
	never := func(string) bool { return false }
	if ok, detail := run("no published ports, host network", clean, never); !ok {
		t.Fatalf("clean container failed: %s", detail)
	}
	if ok, detail := run("no published ports, host network", published, never); ok || !strings.Contains(detail, "publishes ports") {
		t.Fatalf("published ports on a host network container passed: %v %s", ok, detail)
	}
	var dialed []string
	onPrimary := func(addr string) bool {
		dialed = append(dialed, addr)
		return addr == "192.0.2.10:5955"
	}
	if ok, detail := run("traefik manager listens on 127.0.0.1 only", clean, onPrimary); ok || !strings.Contains(detail, "answers on 192.0.2.10") {
		t.Fatalf("a port answering on the primary IP passed: %v %s", ok, detail)
	}
	if len(dialed) != 1 || dialed[0] != "192.0.2.10:5955" {
		t.Fatalf("dialed %v", dialed)
	}
	if ok, detail := run("traefik manager listens on 127.0.0.1 only", clean, never); !ok {
		t.Fatalf("loopback only failed: %s", detail)
	}
	primaryIP = func() string { return "" }
	if ok, _ := run("traefik manager listens on 127.0.0.1 only", clean, func(string) bool { t.Fatal("dialed without a primary IP"); return true }); !ok {
		t.Fatal("no primary IP must not fail the check")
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

func nativeRouteHost(t *testing.T) (*nativeTraefikHost, *answers.Answers, string) {
	t.Helper()
	h, a := newNativeTraefikHost(t)
	a.Config.Dir = t.TempDir()
	h.paths[a.Config.Dir] = pathInfo{UID: 60003, GID: 60003, Perm: 0o755, Dir: true}
	h.paths["/srv/tm-test-signals"] = pathInfo{UID: 60003, GID: 60003, Perm: 0o755, Dir: true}
	return h, a, filepath.Join(a.Config.Dir, render.NativeRouteFile)
}

func renderedRoute(t *testing.T, a *answers.Answers) (*render.Output, string) {
	t.Helper()
	out, err := render.Render(render.Input{Answers: a, ContainerUser: "60003:60003"})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Files {
		if f.Path == filepath.Join(a.Config.Dir, render.NativeRouteFile) {
			return out, f.Content
		}
	}
	t.Fatal("no route rendered")
	return nil, ""
}

func TestGuardNativeRoute(t *testing.T) {
	_, a, route := nativeRouteHost(t)
	_, content := renderedRoute(t, a)
	b := a.Clone()
	b.Access.Middlewares = []string{"tailnet-only@file"}
	next, nextContent := renderedRoute(t, b)
	if nextContent == content {
		t.Fatal("the middleware did not change the route")
	}
	owned := map[string]string{route: state.Hash([]byte(content))}
	cases := []struct {
		name    string
		on      string
		owned   map[string]string
		wantErr string
	}{
		{"missing", "", owned, ""},
		{"unchanged since tm wrote it", content, owned, ""},
		{"already the new content", nextContent, nil, ""},
		{"changed since tm wrote it", content + "# edit\n", owned, "was changed since tm wrote it"},
		{"not written by tm", content, nil, "tm did not write it"},
		{"foreign file", "http: {}\n", nil, "tm did not write it"},
	}
	for _, c := range cases {
		os.Remove(route)
		if c.on != "" {
			if err := os.WriteFile(route, []byte(c.on), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		err := quiet().guardNativeRoute(b, c.owned, next, false)
		if c.wantErr == "" && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr) || !strings.Contains(err.Error(), "access.middlewares")) {
			t.Errorf("%s: got %v", c.name, err)
		}
		var buf bytes.Buffer
		if err := (&Installer{UI: ui.NewPlain(&buf)}).guardNativeRoute(b, c.owned, next, true); err != nil {
			t.Errorf("%s: the dry run must only warn: %v", c.name, err)
		}
		if (c.wantErr != "") != strings.Contains(buf.String(), "the install refuses this") {
			t.Errorf("%s: dry run output %q", c.name, buf.String())
		}
	}
}

func TestReconfigureRefusesAChangedRoute(t *testing.T) {
	_, a, route := nativeRouteHost(t)
	_, content := renderedRoute(t, a)
	edited := content + "      middlewares:\n        - handmade@file\n"
	if err := os.WriteFile(route, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	st := state.New(a, "test", "docker compose")
	st.Path = filepath.Join(t.TempDir(), "state.yml")
	st.OwnedFiles = map[string]string{route: state.Hash([]byte(content))}
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: []string{"false"}, Yes: true}
	err := in.Reconfigure(context.Background(), st, func(a *answers.Answers) error {
		a.Access.Middlewares = []string{"tailnet-only@file"}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "was changed since tm wrote it") {
		t.Fatalf("err = %v", err)
	}
	if got, _ := os.ReadFile(route); string(got) != edited {
		t.Fatalf("the edited route was rewritten:\n%s", got)
	}
	if len(st.Answers.Access.Middlewares) != 0 || host.Exists(st.Path) {
		t.Fatal("the saved answers must stay as they were")
	}
}

func TestReconfigureChecksTheRouteBeforeCreatingFolders(t *testing.T) {
	h, a, route := nativeRouteHost(t)
	delete(h.paths, "/srv/tm-test-signals")
	if err := os.WriteFile(route, []byte("http:\n  routers: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := state.New(a, "test", "docker compose")
	st.Path = filepath.Join(t.TempDir(), "state.yml")
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: []string{"false"}, Yes: true}
	err := in.Reconfigure(context.Background(), st, func(*answers.Answers) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "tm did not write it") {
		t.Fatalf("err = %v", err)
	}
	if len(h.created) != 0 || len(h.chowned) != 0 {
		t.Fatalf("a refused route must leave folders alone: created %v chowned %v", h.created, h.chowned)
	}
}

func TestInstallRefusesARouteTmDidNotWrite(t *testing.T) {
	_, a, route := nativeRouteHost(t)
	a.Dir = filepath.Join(t.TempDir(), "new")
	if err := os.WriteFile(route, []byte("http:\n  routers: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{}), Compose: []string{"false"}, Yes: true}
	if _, err := in.Install(context.Background(), a, Options{}); err == nil || !strings.Contains(err.Error(), "tm did not write it") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(a.Dir); err == nil {
		t.Fatal("nothing may be written")
	}
	if got, _ := os.ReadFile(route); string(got) != "http:\n  routers: {}\n" {
		t.Fatal("the route was replaced")
	}
}

func TestBackupOfAMissingFileIsSkipped(t *testing.T) {
	a := answers.Defaults(answers.ModeTMDocker)
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	if err := in.backup(a, filepath.Join(t.TempDir(), "gone.yml")); err != nil {
		t.Fatal(err)
	}
}

func TestAMissingTrackedFileIsWrittenWithoutAsking(t *testing.T) {
	dir := t.TempDir()
	gone := filepath.Join(dir, "traefik-manager.yml")
	if askOverwrite(true, gone) {
		t.Fatal("a deleted file must be written again without asking")
	}
	kept := filepath.Join(dir, "kept.yml")
	if err := os.WriteFile(kept, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !askOverwrite(true, kept) {
		t.Fatal("a changed file must still be confirmed")
	}
	if askOverwrite(false, kept) {
		t.Fatal("an unchanged file needs no question")
	}
}

func TestReconfigureSaysAMissingTrackedFileIsWrittenAgain(t *testing.T) {
	dir := t.TempDir()
	kept := filepath.Join(dir, "kept.yml")
	if err := os.WriteFile(kept, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	in := &Installer{UI: ui.NewPlain(&buf)}
	a := answers.Defaults(answers.ModeTMDocker)
	files := []render.File{{Path: "traefik-manager.yml"}, {Path: "same.yml"}}
	overwrite, err := in.confirmOverwrites(a, dir, files, map[string]bool{"traefik-manager.yml": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(overwrite) != 0 {
		t.Fatalf("nothing should be asked: %v", overwrite)
	}
	if !strings.Contains(buf.String(), "traefik-manager.yml was missing, tm writes it again") {
		t.Fatalf("expected the missing file line, got %q", buf.String())
	}
	if strings.Contains(buf.String(), "same.yml") {
		t.Fatalf("an unchanged file needs no line: %q", buf.String())
	}
}
