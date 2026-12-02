package installer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

type nativeHost struct {
	*fakeHost
	cmds   []*exec.Cmd
	owned  []string
	owners map[string]uint32
	unit   string
}

var testAccounts = map[string]host.Account{
	"root":            {Name: "root"},
	"alice":           {Name: "alice", UID: 60001, GID: 60001},
	"bob":             {Name: "bob", UID: 60002, GID: 60002},
	"traefik-manager": {Name: "traefik-manager", UID: 60003, GID: 60003},
}

func quiet() *Installer { return &Installer{UI: ui.NewPlain(&bytes.Buffer{})} }

func newNativeHost(t *testing.T, dirOwner, unit string) (*nativeHost, *answers.Answers) {
	t.Helper()
	n := &nativeHost{fakeHost: newFakeHost(t), owners: map[string]uint32{}, unit: unit}
	dir := t.TempDir()
	a := answers.Defaults(answers.ModeTMNative)
	a.Native.ServiceUser = false
	a.Native.InstallDir = filepath.Join(dir, "opt")
	a.Native.DataDir = filepath.Join(dir, "data")
	a.Finalize()
	for _, d := range []string{a.Native.InstallDir, a.Native.DataDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if dirOwner != "" {
			n.owners[d] = testAccounts[dirOwner].UID
		}
	}
	origOwner, origOwn, origNew, origUnit, origLookup, origID := ownerOf, createOwned, checkNewDir, unitUser, host.LookupAccount, host.LookupAccountID
	t.Cleanup(func() {
		ownerOf, createOwned, checkNewDir, unitUser, host.LookupAccount, host.LookupAccountID = origOwner, origOwn, origNew, origUnit, origLookup, origID
	})
	ownerOf = func(p string) (uint32, error) {
		if uid, ok := n.owners[p]; ok {
			return uid, nil
		}
		return 0, os.ErrNotExist
	}
	createOwned = func(_ context.Context, path string, acct host.Account) error {
		n.owned = append(n.owned, filepath.Base(path)+" "+acct.Name)
		return os.MkdirAll(path, 0o755)
	}
	checkNewDir = func(string) error { return nil }
	origExists, origAdd, origGroup := userExists, addSystemUser, addUserToGroup
	t.Cleanup(func() { userExists, addSystemUser, addUserToGroup = origExists, origAdd, origGroup })
	userExists = func(string) bool { return true }
	addSystemUser = func(context.Context, string) error { t.Error("no user may be created"); return nil }
	addUserToGroup = func(context.Context, string, string) error { return nil }
	unitUser = func(context.Context) (string, bool, error) {
		if n.unit == "" {
			return "root", false, nil
		}
		return n.unit, true, nil
	}
	host.LookupAccount = func(name string) (host.Account, error) {
		if acct, ok := testAccounts[name]; ok {
			return acct, nil
		}
		return host.Account{}, errors.New("unknown user " + name)
	}
	host.LookupAccountID = func(uid string) (host.Account, error) {
		for _, acct := range testAccounts {
			if host.ID(acct.UID) == uid {
				return acct, nil
			}
		}
		return host.Account{}, errors.New("unknown id " + uid)
	}
	prev := runCmd
	runCmd = func(cmd *exec.Cmd) error {
		n.cmds = append(n.cmds, cmd)
		return prev(cmd)
	}
	return n, a
}

func namedCaller(t *testing.T) {
	t.Helper()
	prev := host.LookupAccountID
	t.Cleanup(func() { host.LookupAccountID = prev })
	host.LookupAccountID = func(uid string) (host.Account, error) {
		if uid == strconv.Itoa(os.Geteuid()) {
			return host.Account{Name: "carol"}, nil
		}
		return prev(uid)
	}
}

func stepsInOrder(msg string) bool {
	at := -1
	for _, step := range []string{"systemctl stop", "User[[:space:]]*=/d", "daemon-reload", "systemctl show -p User", "&& sudo chown -hR", ":$(id -g ", "&& sudo systemctl start", serviceUserDocs} {
		next := strings.Index(msg, step)
		if next <= at {
			return false
		}
		at = next
	}
	return !strings.Contains(msg, "--section")
}

func TestBuildUser(t *testing.T) {
	cases := []struct {
		name, dir, unit, want string
		service               bool
	}{
		{"owner runs the service", "alice", "alice", "alice", false},
		{"no unit yet", "alice", "", "alice", false},
		{"root unit with a user directory", "alice", "root", "", false},
		{"user unit with a root directory", "root", "bob", "", false},
		{"two users", "alice", "bob", "", false},
		{"root everywhere", "root", "root", "", false},
		{"unknown unit user", "alice", "ghost", "", false},
		{"service user", "traefik-manager", "traefik-manager", "traefik-manager", true},
		{"service user with a root unit", "traefik-manager", "root", "", true},
		{"service user with a root directory", "root", "traefik-manager", "", true},
		{"service user with another directory owner", "alice", "traefik-manager", "", true},
		{"missing directory", "", "alice", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, a := newNativeHost(t, c.dir, c.unit)
			a.Native.ServiceUser = c.service
			got, err := quiet().buildUser(context.Background(), a)
			if c.want == "" {
				if err == nil || !stepsInOrder(err.Error()) {
					t.Fatalf("expected a refusal with the way out, got %q %v", got, err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %q %v, want %q", got, err, c.want)
			}
		})
	}
}

func TestBuildUserChecksTheCheckoutAndTheVenv(t *testing.T) {
	for _, sub := range []string{".git", "venv"} {
		n, a := newNativeHost(t, "alice", "alice")
		n.owners[filepath.Join(a.Native.InstallDir, sub)] = 60002
		if _, err := quiet().buildUser(context.Background(), a); err == nil {
			t.Errorf("%s of another user must be refused", sub)
		}
	}
}

func TestInstallOwnerRefusesSymlinks(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := installOwner(link); err == nil {
		t.Fatal("a symbolic link must be refused")
	}
	if uid, err := installOwner(dir); err != nil || int(uid) != os.Geteuid() {
		t.Fatalf("got %d %v", uid, err)
	}
}

func TestUpdateNativeBuildsAsTheOwnerAndChangesNoOwnership(t *testing.T) {
	t.Setenv("USER", "alice")
	n, a := newNativeHost(t, "alice", "alice")
	heads := 0
	outputCmd = func(*exec.Cmd) (string, error) { heads++; return strconv.Itoa(heads), nil }
	if _, err := quiet().updateNative(context.Background(), savedState(t, a)); err != nil {
		t.Fatal(err)
	}
	if len(n.owned) != 0 {
		t.Fatalf("an update must not change ownership: %v", n.owned)
	}
	if len(n.cmds) != 6 {
		t.Fatalf("ran:\n%s", strings.Join(n.ran, "\n"))
	}
	for _, cmd := range n.cmds[:5] {
		if cmd.Dir != "/" || cmd.Stdin == nil || cmd.Stdin == os.Stdin {
			t.Errorf("builders run in / without the terminal: dir %q %v", cmd.Dir, cmd.Args)
		}
		if os.Geteuid() == 0 {
			if cmd.SysProcAttr == nil || cmd.SysProcAttr.Credential == nil || cmd.SysProcAttr.Credential.Uid != 60001 || !cmd.SysProcAttr.Setsid {
				t.Errorf("must run as the owner: %v", cmd.Args)
			}
			continue
		}
		if line := strings.Join(cmd.Args, " "); !strings.HasPrefix(line, "sudo -u alice ") && cmd.Err == nil {
			t.Errorf("must run as the owner: %s", line)
		}
	}
}

func TestUpdateNativeRefusesWithoutRunningAnything(t *testing.T) {
	for _, c := range [][2]string{{"root", "root"}, {"alice", "root"}, {"root", "alice"}} {
		n, a := newNativeHost(t, c[0], c[1])
		_, err := quiet().updateNative(context.Background(), savedState(t, a))
		if err == nil || !stepsInOrder(err.Error()) {
			t.Fatalf("%v: err = %v", c, err)
		}
		if len(n.ran) != 0 || len(n.owned) != 0 {
			t.Fatalf("%v: nothing may run: %v %v", c, n.ran, n.owned)
		}
	}
}

func TestRunUserKeepsTheUnitUserAndRefusesAChange(t *testing.T) {
	n, a := newNativeHost(t, "alice", "bob")
	namedCaller(t)
	caller := host.CurrentUser()
	callerAccount := host.Account{Name: caller, UID: 60009, GID: 60009}
	lookup := host.LookupAccount
	host.LookupAccount = func(name string) (host.Account, error) {
		if name == caller {
			return callerAccount, nil
		}
		return lookup(name)
	}
	in, ctx := quiet(), context.Background()
	if got, err := in.runUser(ctx, a, a); err != nil || got != "bob" {
		t.Fatalf("got %q %v", got, err)
	}
	svc := a.Clone()
	svc.Native.ServiceUser = true
	for _, c := range [][2]*answers.Answers{{svc, a}, {a, svc}, {svc, svc}} {
		if _, err := in.runUser(ctx, c[0], c[1]); err == nil || !stepsInOrder(err.Error()) {
			t.Errorf("expected a refusal with the steps, got %v", err)
		}
	}
	n.unit = caller
	if got, err := in.runUser(ctx, a, svc); err != nil || got != n.unit {
		t.Fatalf("a user changed by hand can be recorded: %q %v", got, err)
	}
	n.unit = nativeUser
	if got, err := in.runUser(ctx, svc, a); err != nil || got != nativeUser {
		t.Fatalf("a user changed by hand can be recorded: %q %v", got, err)
	}
	if got, err := in.runUser(ctx, svc, svc); err != nil || got != nativeUser {
		t.Fatalf("got %q %v", got, err)
	}
	callerAccount = host.Account{Name: caller}
	if _, err := in.runUser(ctx, a, svc); !errors.Is(err, errInstallAsRoot) {
		t.Errorf("the steps must not lead to root: %v", err)
	}
	spaced := a.Clone()
	spaced.Native.DataDir = "/srv/a b;c"
	if msg := manualSteps(spaced, "alice"); !strings.Contains(msg, " '/srv/a b;c' && ") {
		t.Errorf("steps: %s", msg)
	}
	full := a.Clone()
	full.Mode = answers.ModeFullNative
	if msg := manualSteps(full, nativeUser); !strings.Contains(msg, answers.NativeTraefikStateDir) || !strings.Contains(msg, "stop traefik traefik-manager") || !stepsInOrder(msg) {
		t.Errorf("steps: %s", msg)
	}
}

func TestRunUserForAMissingUnit(t *testing.T) {
	n, a := newNativeHost(t, "alice", "")
	namedCaller(t)
	lookup := host.LookupAccount
	uid, broken := uint32(60001), false
	host.LookupAccount = func(name string) (host.Account, error) {
		if broken {
			return host.Account{}, errors.New("no lookup")
		}
		if name == host.CurrentUser() {
			return host.Account{Name: name, UID: uid}, nil
		}
		return lookup(name)
	}
	in, ctx := quiet(), context.Background()
	refused := func(what string, a, prev *answers.Answers) {
		t.Helper()
		if got, err := in.runUser(ctx, a, prev); err == nil || !strings.Contains(err.Error(), "restore the unit file") {
			t.Errorf("%s: got %q %v", what, got, err)
		}
	}
	svc := a.Clone()
	svc.Native.ServiceUser = true
	if got, err := in.runUser(ctx, a, a); err != nil || got != host.CurrentUser() {
		t.Fatalf("the owner writes it again: %q %v", got, err)
	}
	refused("another owner", svc, svc)
	uid = 60002
	refused("another caller", a, a)
	broken = true
	refused("an unknown caller", a, a)
	broken, uid = false, 0
	refused("root with a user directory", a, a)
	n.owners[a.Native.InstallDir] = 0
	refused("root with a root directory", a, a)
	n.owners[a.Native.InstallDir] = testAccounts[nativeUser].UID
	if got, err := in.runUser(ctx, svc, svc); err != nil || got != nativeUser {
		t.Fatalf("got %q %v", got, err)
	}
	broken = true
	for _, name := range []string{"root", "0"} {
		if !rootWanted(name) {
			t.Errorf("%s is root even when the lookup fails", name)
		}
	}
}

func TestManualStepsGuardTheOwnerChange(t *testing.T) {
	_, a := newNativeHost(t, nativeUser, "root")
	full := a.Clone()
	full.Mode = answers.ModeFullNative
	u := "User=" + nativeUser
	cases := []struct {
		a            *answers.Answers
		traefik, tm  string
		active, runs bool
	}{
		{a, "", u, false, true},
		{a, "", "User=", false, false},
		{a, "", "User=root", false, false},
		{a, "", u + "2", false, false},
		{a, "", u, true, false},
		{full, u, u, false, true},
		{full, "User=", u, false, false},
		{full, "User=root", u, false, false},
		{full, u, "User=root", false, false},
	}
	for _, c := range cases {
		msg := manualSteps(c.a, nativeUser)
		i := strings.Index(msg, "systemctl show -p User")
		line, _, _ := strings.Cut(msg[i:], "\n")
		dir := t.TempDir()
		log := filepath.Join(dir, "log")
		active := "1"
		if c.active {
			active = "0"
		}
		systemctl := "#!/bin/sh\ncase \"$*\" in\n\"show -p User traefik\") echo '" + c.traefik + "';;\n\"show -p User traefik-manager\") echo '" + c.tm + "';;\nis-active*) exit " + active + ";;\nesac\n"
		sudo := "#!/bin/sh\necho \"$*\" >> '" + log + "'\n"
		for name, body := range map[string]string{"systemctl": systemctl, "sudo": sudo} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("sh", "-c", line)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		_ = cmd.Run()
		ran, _ := os.ReadFile(log)
		if got := strings.Contains(string(ran), "chown") && strings.Contains(string(ran), "start"); got != c.runs || !c.runs && len(ran) > 0 {
			t.Errorf("%+v ran %q", c, ran)
		}
	}
	if msg := manualSteps(full, nativeUser); !strings.Contains(msg, unitPathFor(traefikUnit)+" "+unitPathFor(nativeUnit)) {
		t.Errorf("steps: %s", msg)
	}
}

func TestManualStepsOnlyContinueOnTheNewUser(t *testing.T) {
	_, a := newNativeHost(t, "alice", "root")
	for name, unit := range map[string]string{
		"no user":   "[Unit]\nDescription=x\n\n[Service]\nExecStart=/x\n",
		"root":      "[Service]\nUser=root\nExecStart=/x\n",
		"two users": "[Service]\n User = bob\nExecStart=/x\nUser=root\n",
	} {
		msg := manualSteps(a, "alice")
		i := strings.Index(msg, "sudo sed ")
		line, _, _ := strings.Cut(msg[i:], "\n")
		file := filepath.Join(t.TempDir(), "unit")
		if err := os.WriteFile(file, []byte(unit), 0o644); err != nil {
			t.Fatal(err)
		}
		line = strings.Replace(strings.TrimPrefix(line, "sudo "), unitPathFor(nativeUnit), file, 1)
		if out, err := exec.Command("sh", "-c", line).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", line, err, out)
		}
		got, err := os.ReadFile(file)
		if err != nil || strings.Count(string(got), "User") != 1 || !strings.Contains(string(got), "[Service]\nUser=alice\n") {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	for _, user := range []string{"DOM\\user", "a/b", "a b", "-x", "a&b", "root", "0", ""} {
		if msg := manualSteps(a, user); strings.Contains(msg, "sudo") || !strings.Contains(msg, serviceUserDocs) {
			t.Errorf("%q: %s", user, msg)
		}
	}
}

func TestInstallBuildsEverythingAsTheBuilder(t *testing.T) {
	for _, checkout := range []bool{false, true} {
		n, a := newNativeHost(t, "alice", "")
		if checkout {
			writeGitConfig(t, a.Native.InstallDir, "[remote \"origin\"]\n\turl = "+nativeRepo+"\n")
		}
		in, ctx := quiet(), context.Background()
		if err := in.cloneOrPullNative(ctx, a, "alice"); err != nil {
			t.Fatal(err)
		}
		if err := in.buildNativeVenv(ctx, a.Native.InstallDir, "alice"); err != nil {
			t.Fatal(err)
		}
		if len(n.cmds) != 4 {
			t.Fatalf("ran %v", n.ran)
		}
		for _, cmd := range n.cmds {
			if cmd.Dir != "/" || cmd.Stdin == nil || cmd.Stdin == os.Stdin {
				t.Errorf("builders run in / without the terminal: %q %v", cmd.Dir, cmd.Args)
			}
			if os.Geteuid() == 0 {
				if cmd.SysProcAttr == nil || cmd.SysProcAttr.Credential == nil || cmd.SysProcAttr.Credential.Uid != 60001 {
					t.Errorf("must run as the builder: %v", cmd.Args)
				}
			} else if line := strings.Join(cmd.Args, " "); !strings.HasPrefix(line, "sudo -u alice ") && cmd.Err == nil {
				t.Errorf("must run as the builder: %s", line)
			}
		}
	}
}

func TestSystemdUnitUser(t *testing.T) {
	newFakeHost(t)
	for out, want := range map[string]string{"LoadState=loaded\nUser=alice": "alice", "LoadState=loaded\nUser=": "root", "User=0\nLoadState=loaded": "0"} {
		outputCmd = func(*exec.Cmd) (string, error) { return out, nil }
		if got, found, err := systemdUnitUser(context.Background()); err != nil || !found || got != want {
			t.Errorf("%q = %q %v %v", out, got, found, err)
		}
	}
	outputCmd = func(*exec.Cmd) (string, error) { return "LoadState=not-found\nUser=", nil }
	if _, found, err := systemdUnitUser(context.Background()); found || err != nil {
		t.Errorf("found %v %v", found, err)
	}
	outputCmd = func(*exec.Cmd) (string, error) { return "", errors.New("no bus") }
	if _, _, err := systemdUnitUser(context.Background()); err == nil {
		t.Error("an unreadable unit must be an error")
	}
}

func writeGitConfig(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstallDirAcceptsOnlyEmptyOrOurCheckout(t *testing.T) {
	origin := func(url string) string {
		return "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = " + url + "\n\tfetch = +refs\n"
	}
	cases := []struct {
		name, body   string
		checkout, ok bool
	}{
		{"ours", origin(nativeRepo), true, true},
		{"ours without .git", origin(strings.TrimSuffix(nativeRepo, ".git")), true, true},
		{"another repo", origin("https://example.com/x.git"), false, false},
		{"no origin", "[core]\n", false, false},
		{"include only", "[include]\n\tpath = /etc/x\n", false, false},
		{"two urls", origin(nativeRepo) + "\turl = https://example.com/x.git\n", false, false},
		{"other section", "[remote \"up\"]\n\turl = " + nativeRepo + "\n", false, false},
	}
	for _, c := range cases {
		dir := t.TempDir()
		writeGitConfig(t, dir, c.body)
		got, err := checkInstallDir(dir)
		if got != c.checkout || (err == nil) != c.ok {
			t.Errorf("%s: %v %v", c.name, got, err)
		}
	}
	empty := t.TempDir()
	if got, err := checkInstallDir(empty); got || err != nil {
		t.Errorf("empty: %v %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(empty, "other"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := checkInstallDir(empty); err == nil {
		t.Error("another directory must be refused")
	}
	linked := t.TempDir()
	writeGitConfig(t, linked, origin(nativeRepo))
	moved := filepath.Join(t.TempDir(), "config")
	if err := os.Rename(filepath.Join(linked, ".git", "config"), moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, filepath.Join(linked, ".git", "config")); err != nil {
		t.Fatal(err)
	}
	if _, err := checkInstallDir(linked); err == nil {
		t.Error("a linked config must be refused")
	}
}

func TestCloneOrPullRunsNothingInAForeignDirectory(t *testing.T) {
	n, a := newNativeHost(t, "alice", "")
	writeGitConfig(t, a.Native.InstallDir, "[remote \"origin\"]\n\turl = https://example.com/x.git\n")
	if err := quiet().cloneOrPullNative(context.Background(), a, "alice"); err == nil {
		t.Fatal("expected a refusal")
	}
	if len(n.ran) != 0 || len(n.owned) != 0 {
		t.Fatalf("nothing may run: %v %v", n.ran, n.owned)
	}
}

func TestPasswordResetRunsAsTheVerifiedUser(t *testing.T) {
	for _, c := range []struct {
		dir, unit string
		ok        bool
	}{{"alice", "alice", true}, {"root", "root", false}, {"alice", "root", false}} {
		_, a := newNativeHost(t, c.dir, c.unit)
		if err := os.MkdirAll(filepath.Join(a.Native.InstallDir, "venv", "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(a.Native.InstallDir, "venv", "bin", "flask"), nil, 0o755); err != nil {
			t.Fatal(err)
		}
		secret := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.WriteFile(secret, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, filepath.Join(a.Native.DataDir, "manager.yml")); err != nil {
			t.Fatal(err)
		}
		plan, err := quiet().planFor(context.Background(), state.New(a, "test", ""), []string{"reset-password"})
		if (err == nil) != c.ok {
			t.Fatalf("%+v: %v", c, err)
		}
		if c.ok && plan.Owner != c.dir {
			t.Errorf("runs as %q, want %q", plan.Owner, c.dir)
		}
	}
}

func TestReconfigureRefusesAUserChangeBeforeAnythingIsWritten(t *testing.T) {
	n, a := newNativeHost(t, "root", "root")
	st := state.New(a, "test", "")
	st.Path = filepath.Join(t.TempDir(), "tm-state.yml")
	err := quiet().Reconfigure(context.Background(), st, func(a *answers.Answers) error {
		a.Native.ServiceUser = true
		return nil
	})
	if err == nil || !stepsInOrder(err.Error()) {
		t.Fatalf("err = %v", err)
	}
	if len(n.owned) != 0 || len(n.ran) != 0 || st.Answers.Native.ServiceUser || host.Exists(st.Path) {
		t.Fatalf("nothing may change: %v %v", n.owned, n.ran)
	}
}

func TestReconfigureReloadsUnitsEvenWhenWritingFails(t *testing.T) {
	n, a := newNativeHost(t, nativeUser, nativeUser)
	a.Native.ServiceUser = true
	st := state.New(a, "test", "")
	stop := errors.New("stop here")
	n.onRun = func(line string) error {
		if strings.Contains(line, "mkdir -p") {
			return stop
		}
		return nil
	}
	err := quiet().Reconfigure(context.Background(), st, func(*answers.Answers) error { return nil })
	if !errors.Is(err, stop) {
		t.Fatalf("err = %v", err)
	}
	if len(n.ran) == 0 || !strings.HasSuffix(n.ran[len(n.ran)-1], "systemctl daemon-reload") {
		t.Fatalf("ran %v", n.ran)
	}
	if !strings.Contains(n.ran[0], "mkdir -p -- "+filepath.Join(a.Native.DataDir, "backups")) || os.Geteuid() != 0 && !strings.Contains(strings.Join(n.cmds[0].Args, " "), "-u "+nativeUser) {
		t.Fatalf("the service user must create its directories: %v", n.cmds[0].Args)
	}
}

func TestInstallPathsAreCheckedBeforeAnythingRuns(t *testing.T) {
	for _, mode := range []answers.Mode{answers.ModeTMNative, answers.ModeFullNative} {
		n, a := newNativeHost(t, nativeUser, "")
		a.Mode = mode
		a.Native.ServiceUser = true
		a.Domain, a.Deployment, a.TLS.Method = "example.test", answers.DeploymentInternal, answers.TLSNone
		a.Finalize()
		n.owners[a.Native.DataDir] = 0
		if mode == answers.ModeFullNative {
			n.owners[a.Native.DataDir] = testAccounts[nativeUser].UID
			n.owners[answers.NativeTraefikLogDir] = 0
		}
		_, err := quiet().Install(context.Background(), a, Options{})
		if err == nil || !strings.Contains(err.Error(), "does not belong to "+nativeUser) {
			t.Fatalf("%s: err = %v", mode, err)
		}
		if len(n.ran) != 0 || len(n.owned) != 0 {
			t.Fatalf("%s: nothing may run: %v %v", mode, n.ran, n.owned)
		}
	}
}

func TestEnsureOwnedNeverTakesAnExistingDirectory(t *testing.T) {
	n, a := newNativeHost(t, "root", "")
	if err := ensureOwned(context.Background(), a.Native.DataDir, nativeUser); err == nil || len(n.owned) != 0 {
		t.Fatalf("%v %v", err, n.owned)
	}
	fresh := a.Native.DataDir + "-new"
	if err := ensureOwned(context.Background(), fresh, nativeUser); err != nil || len(n.owned) != 1 {
		t.Fatalf("%v %v", err, n.owned)
	}
}

func TestServiceFilesAreWrittenAsTheServiceUser(t *testing.T) {
	n, a := newNativeHost(t, nativeUser, nativeUser)
	a.Native.ServiceUser = true
	in := quiet()
	in.useServiceUser(nativeUser)
	file := filepath.Join(a.Native.DataDir, "f")
	out := &render.Output{Files: []render.File{{Path: file, Content: "x", Mode: 0o600}}}
	if err := in.writeOutput(a, out, state.New(a, "test", ""), nil); err != nil {
		t.Fatal(err)
	}
	if len(n.cmds) != 1 || !strings.HasSuffix(strings.Join(n.cmds[0].Args, " "), "sh "+file+" 0600") || n.cmds[0].Stdin == nil {
		t.Fatalf("ran %v", n.ran)
	}
	if host.Exists(file) {
		t.Fatal("the caller must not write it")
	}
	in.useServiceUser("root")
	if in.serviceOwned(a, file) {
		t.Fatal("root is not a service user")
	}
}

func TestBackupOfServiceFilesSkipsLinks(t *testing.T) {
	_, a := newNativeHost(t, nativeUser, nativeUser)
	a.Mode = answers.ModeFullNative
	orig := serviceBackupDir
	serviceBackupDir = filepath.Join(t.TempDir(), "backups")
	t.Cleanup(func() { serviceBackupDir = orig })
	in := quiet()
	in.useServiceUser(nativeUser)
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(a.Native.DataDir, "traefik.yml")
	if err := os.Symlink(secret, file); err != nil {
		t.Fatal(err)
	}
	if err := in.backup(a, file); err == nil || host.Exists(serviceBackupDir) {
		t.Fatalf("a link must not be copied: %v", err)
	}
	if err := errors.Join(os.Remove(file), os.WriteFile(file, []byte("c"), 0o640), os.Chmod(file, 0o640)); err != nil {
		t.Fatal(err)
	}
	if err := in.backup(a, file); err != nil {
		t.Fatal(err)
	}
	found, _ := filepath.Glob(filepath.Join(serviceBackupDir, "traefik.yml.bak-*"))
	if len(found) != 1 {
		t.Fatalf("backups %v", found)
	}
	fi, _ := os.Stat(found[0])
	dir, _ := os.Stat(serviceBackupDir)
	if fi.Mode().Perm() != 0o640 || dir.Mode().Perm() != 0o700 {
		t.Fatalf("modes %v %v", fi.Mode(), dir.Mode())
	}
}

func TestDockerNeverTakesAnExistingDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
	n, _ := newNativeHost(t, "", "")
	dir := filepath.Join(t.TempDir(), "taken")
	if err := os.Mkdir(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if err := prepareDockerDir(context.Background(), dir); err == nil || len(n.owned) != 0 {
		t.Fatalf("%v %v", err, n.owned)
	}
}
