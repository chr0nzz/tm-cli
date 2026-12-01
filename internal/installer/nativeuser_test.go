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
	origOwner, origOwn, origTrusted, origUnit, origLookup, origID := ownerOf, ownPath, trustedPath, unitUser, host.LookupAccount, host.LookupAccountID
	t.Cleanup(func() {
		ownerOf, ownPath, trustedPath, unitUser, host.LookupAccount, host.LookupAccountID = origOwner, origOwn, origTrusted, origUnit, origLookup, origID
	})
	ownerOf = func(p string) (uint32, error) {
		if uid, ok := n.owners[p]; ok {
			return uid, nil
		}
		return 0, os.ErrNotExist
	}
	ownPath = func(_ context.Context, args ...string) error {
		line := args[0] + " " + filepath.Base(args[1]) + " " + args[2]
		n.owned = append(n.owned, line)
		if args[0] == "rename" {
			return os.Rename(args[1], filepath.Join(filepath.Dir(args[1]), args[2]))
		}
		return nil
	}
	trustedPath = func(string) error { return nil }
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
				if err == nil || !strings.Contains(err.Error(), serviceUserSection) {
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
	if err := quiet().updateNative(context.Background(), a); err != nil {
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
		err := quiet().updateNative(context.Background(), a)
		if err == nil || !strings.Contains(err.Error(), serviceUserSection) {
			t.Fatalf("%v: err = %v", c, err)
		}
		if len(n.ran) != 0 || len(n.owned) != 0 {
			t.Fatalf("%v: nothing may run: %v %v", c, n.ran, n.owned)
		}
	}
}

func TestRunUserKeepsTheUnitUser(t *testing.T) {
	_, a := newNativeHost(t, "alice", "bob")
	in, ctx := quiet(), context.Background()
	if got, err := in.runUser(ctx, a, a); err != nil || got != "bob" {
		t.Fatalf("got %q %v", got, err)
	}
	svc := a.Clone()
	svc.Native.ServiceUser = true
	if got, _ := in.runUser(ctx, svc, a); got != nativeUser {
		t.Fatalf("got %q", got)
	}
	if got, _ := in.runUser(ctx, a, svc); got == "bob" || got == nativeUser {
		t.Fatalf("leaving the service user must use the invoking user, got %q", got)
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

func TestPlanHandover(t *testing.T) {
	in, ctx := quiet(), context.Background()
	n, a := newNativeHost(t, "root", "root")
	a.Native.ServiceUser = true
	for _, f := range []string{"manager.yml", "manager.yml.bak", ".otp_key", "backups"} {
		if err := os.WriteFile(filepath.Join(a.Native.DataDir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h, err := in.planHandover(ctx, a, nativeUser)
	if err != nil {
		t.Fatalf("%+v %v", h, err)
	}
	if err := in.handOverData(ctx, a, h); err != nil || strings.Join(n.owned, ",") != "tree data 60003" {
		t.Fatalf("%v %v", n.owned, err)
	}

	if err := os.WriteFile(filepath.Join(a.Native.DataDir, "photos"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := in.planHandover(ctx, a, nativeUser); err == nil || !strings.Contains(err.Error(), "photos") {
		t.Errorf("a shared data directory must be refused: %v", err)
	}
	if err := os.Remove(filepath.Join(a.Native.DataDir, "photos")); err != nil {
		t.Fatal(err)
	}

	n.owners[a.Native.DataDir] = 60002
	if _, err := in.planHandover(ctx, a, nativeUser); err == nil {
		t.Error("a data directory of an unrelated user must be refused")
	}
	trustedPath = func(string) error { return errors.New("not trusted") }
	if _, err := in.planHandover(ctx, a, nativeUser); err == nil {
		t.Error("an untrusted path must be refused")
	}
}

func TestHandoverStopsWhenTheUnitRunsAsSomeoneElse(t *testing.T) {
	n, a := newNativeHost(t, "root", "bob")
	a.Native.ServiceUser = true
	err := quiet().finishHandover(context.Background(), a, &handover{user: nativeUser})
	if err == nil || !strings.Contains(err.Error(), "drop-in") {
		t.Fatalf("err = %v", err)
	}
	if len(n.ran) != 0 || len(n.owned) != 0 {
		t.Fatalf("nothing may run: %v %v", n.ran, n.owned)
	}
}

func TestFailedRebuildPutsThePreviousInstallBack(t *testing.T) {
	n, a := newNativeHost(t, "root", nativeUser)
	a.Native.ServiceUser = true
	marker := filepath.Join(a.Native.InstallDir, "previous")
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	n.onRun = func(line string) error {
		if strings.Contains(line, "git clone") {
			return errors.New("offline")
		}
		return nil
	}
	ownPathPrev := ownPath
	ownPath = func(ctx context.Context, args ...string) error {
		if args[0] == "ensure" {
			return os.MkdirAll(args[1], 0o755)
		}
		return ownPathPrev(ctx, args...)
	}
	in, h := quiet(), &handover{user: nativeUser}
	delete(n.owners, a.Native.InstallDir)
	if err := in.finishHandover(context.Background(), a, h); err == nil {
		t.Fatal("expected the clone to fail")
	}
	in.undoRebuild(context.Background(), a, h)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the previous install must be back: %v", err)
	}
	for _, line := range n.ran {
		if strings.Contains(line, "stop") {
			t.Errorf("the service must keep running: %v", n.ran)
		}
	}
}

func TestReconfigureRefusesTheHandoverWhenTheUnitIsKept(t *testing.T) {
	t.Setenv("TM_REGISTRY", filepath.Join(t.TempDir(), "registry.yml"))
	n, a := newNativeHost(t, "root", "root")
	st := state.New(a, "test", "")
	st.Path = filepath.Join(t.TempDir(), "tm-state.yml")
	st.OwnedFiles = map[string]string{render.NativeUnitPath: "changed"}
	in := quiet()
	in.Confirm = func(string, bool) (bool, error) { return false, nil }
	err := in.Reconfigure(context.Background(), st, func(a *answers.Answers) error {
		a.Native.ServiceUser = true
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "kept as is") {
		t.Fatalf("err = %v", err)
	}
	if len(n.owned) != 0 || st.Answers.Native.ServiceUser {
		t.Fatalf("nothing may change: %v", n.owned)
	}
	if _, err := os.Stat(st.Path); err == nil {
		t.Fatal("the state must not be saved")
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

func TestReconfigureCreatesTheSignalDirAsTheServiceUser(t *testing.T) {
	t.Setenv("TM_REGISTRY", filepath.Join(t.TempDir(), "registry.yml"))
	n, a := newNativeHost(t, nativeUser, nativeUser)
	a.Native.ServiceUser = true
	st := state.New(a, "test", "")
	st.Path = filepath.Join(t.TempDir(), "tm-state.yml")
	signal := filepath.Join(a.Native.DataDir, "signals", "restart.sig")
	stop := errors.New("stop here")
	var lines []string
	n.onRun = func(line string) error {
		lines = append(lines, line)
		return stop
	}
	origMkdir := mkdirAll
	mkdirAll = func(string, os.FileMode) error { return stop }
	t.Cleanup(func() { mkdirAll = origMkdir })
	err := quiet().Reconfigure(context.Background(), st, func(a *answers.Answers) error {
		a.Mounts.StaticConfig = true
		a.Restart.Method = answers.RestartPoisonPill
		a.Restart.SignalFile = signal
		return nil
	})
	if !errors.Is(err, stop) {
		t.Fatalf("err = %v", err)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "mkdir -p "+filepath.Dir(signal)) || !strings.Contains(lines[0], "-u "+nativeUser) && os.Geteuid() != 0 {
		t.Fatalf("the service user must create the directory first: %v", lines)
	}
}
