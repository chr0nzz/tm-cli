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
	"github.com/chr0nzz/tm-cli/internal/ui"
)

type nativeHost struct {
	*fakeHost
	cmds   []*exec.Cmd
	chowns []string
}

func newNativeHost(t *testing.T, dirOwner, unitUser string) (*nativeHost, *answers.Answers) {
	t.Helper()
	n := &nativeHost{fakeHost: newFakeHost(t)}
	dir := t.TempDir()
	a := answers.Defaults(answers.ModeTMNative)
	a.Native.ServiceUser = false
	a.Native.InstallDir = filepath.Join(dir, "opt")
	a.Native.DataDir = filepath.Join(dir, "data")
	a.Finalize()
	if dirOwner != "" {
		if err := os.MkdirAll(a.Native.InstallDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	unit := filepath.Join(dir, "traefik-manager.service")
	if unitUser != "" {
		if err := os.WriteFile(unit, []byte("[Service]\nUser="+unitUser+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	accounts := map[string]host.Account{
		"root":            {Name: "root"},
		"alice":           {Name: "alice", UID: 60001, GID: 60001},
		"bob":             {Name: "bob", UID: 60002, GID: 60002},
		"traefik-manager": {Name: "traefik-manager", UID: 60003, GID: 60003},
	}
	origUnit, origOwner, origTree, origChown, origLookup := unitPathFor, fileOwner, treeOwnedBy, chownTree, host.LookupAccount
	t.Cleanup(func() {
		unitPathFor, fileOwner, treeOwnedBy, chownTree, host.LookupAccount = origUnit, origOwner, origTree, origChown, origLookup
	})
	unitPathFor = func(string) string { return unit }
	fileOwner = func(string) (string, error) {
		if dirOwner == "" {
			return "", errors.New("missing")
		}
		return dirOwner, nil
	}
	treeOwnedBy = func(string, uint32) bool { return false }
	chownTree = func(path, owner string) error {
		n.chowns = append(n.chowns, owner+" "+filepath.Base(path))
		return nil
	}
	host.LookupAccount = func(name string) (host.Account, error) {
		if acct, ok := accounts[name]; ok {
			return acct, nil
		}
		if uid, err := strconv.Atoi(name); err == nil && uid == os.Geteuid() {
			return host.Account{Name: "me", UID: uint32(uid)}, nil
		}
		return host.Account{}, errors.New("unknown user " + name)
	}
	prev := runCmd
	runCmd = func(cmd *exec.Cmd) error {
		n.cmds = append(n.cmds, cmd)
		return prev(cmd)
	}
	return n, a
}

func TestBuildUser(t *testing.T) {
	cases := []struct{ name, dir, unit, want string }{
		{"dir owner", "alice", "alice", "alice"},
		{"dir owner with a root unit", "alice", "root", "alice"},
		{"unit user with a root dir", "root", "bob", "bob"},
		{"dir owner without a unit", "alice", "", "alice"},
		{"unknown dir owner", "4242", "bob", "bob"},
		{"root everywhere", "root", "root", ""},
		{"no unit user", "root", "", ""},
		{"unknown unit user", "root", "ghost", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, a := newNativeHost(t, c.dir, c.unit)
			got, err := (&Installer{UI: ui.NewPlain(&bytes.Buffer{})}).buildUser(a)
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

func TestUpdateNativeBuildsAsTheDirectoryOwner(t *testing.T) {
	t.Setenv("USER", "alice")
	n, a := newNativeHost(t, "alice", "alice")
	heads := 0
	outputCmd = func(*exec.Cmd) (string, error) { heads++; return strconv.Itoa(heads), nil }
	if err := (&Installer{UI: ui.NewPlain(&bytes.Buffer{})}).updateNative(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if len(n.chowns) != 1 || n.chowns[0] != "alice: opt" {
		t.Fatalf("chowns = %v", n.chowns)
	}
	if len(n.cmds) != 6 {
		t.Fatalf("ran:\n%s", strings.Join(n.ran, "\n"))
	}
	for _, cmd := range n.cmds[:5] {
		if os.Geteuid() == 0 {
			if cmd.SysProcAttr == nil || cmd.SysProcAttr.Credential == nil || cmd.SysProcAttr.Credential.Uid != 60001 {
				t.Errorf("must run as the owner: %v", cmd.Args)
			}
			continue
		}
		if !strings.HasPrefix(strings.Join(cmd.Args, " "), "sudo -u alice env HOME="+a.Native.InstallDir) && cmd.Err == nil {
			t.Errorf("must run as the owner: %v", cmd.Args)
		}
	}
}

func TestUpdateNativeRefusesToBuildAsRoot(t *testing.T) {
	n, a := newNativeHost(t, "root", "root")
	err := (&Installer{UI: ui.NewPlain(&bytes.Buffer{})}).updateNative(context.Background(), a)
	if err == nil || !strings.Contains(err.Error(), serviceUserSection) {
		t.Fatalf("err = %v", err)
	}
	if len(n.ran) != 0 || len(n.chowns) != 0 {
		t.Fatalf("nothing may run: %v %v", n.ran, n.chowns)
	}
}

func TestRunUserKeepsTheUnitUser(t *testing.T) {
	_, a := newNativeHost(t, "alice", "bob")
	in := &Installer{UI: ui.NewPlain(&bytes.Buffer{})}
	if got := in.runUser(a, a); got != "bob" {
		t.Fatalf("got %q", got)
	}
	svc := a.Clone()
	svc.Native.ServiceUser = true
	if got := in.runUser(svc, a); got != nativeUser {
		t.Fatalf("got %q", got)
	}
	if got := in.runUser(a, svc); got == "bob" || got == nativeUser {
		t.Fatalf("leaving the service user must use the invoking user, got %q", got)
	}
}

func TestUnitUserReadsDropIns(t *testing.T) {
	_, _ = newNativeHost(t, "alice", "bob")
	path := unitPathFor(nativeUnit)
	if err := os.MkdirAll(path+".d", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path+".d", "10-user.conf"), []byte("[Service]\nUser=alice\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := nativeUnitUser(); !ok || got != "alice" {
		t.Fatalf("got %q %v", got, ok)
	}
}

func TestInstallBuilderForAFreshInstall(t *testing.T) {
	_, a := newNativeHost(t, "", "")
	got, err := (&Installer{UI: ui.NewPlain(&bytes.Buffer{})}).installBuilder(context.Background(), a)
	if os.Geteuid() == 0 {
		if !errors.Is(err, errInstallAsRoot) {
			t.Fatalf("err = %v", err)
		}
		return
	}
	if err != nil || got != host.CurrentUser() {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestInstallLeavesOtherDirectoriesAlone(t *testing.T) {
	n, a := newNativeHost(t, "alice", "")
	if err := os.WriteFile(filepath.Join(a.Native.InstallDir, "other"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err := (&Installer{UI: ui.NewPlain(&bytes.Buffer{})}).cloneOrPullNative(context.Background(), a, "alice")
	if err == nil || !strings.Contains(err.Error(), "not a Traefik Manager checkout") {
		t.Fatalf("err = %v", err)
	}
	if len(n.ran) != 0 || len(n.chowns) != 0 {
		t.Fatalf("nothing may run: %v %v", n.ran, n.chowns)
	}
}

func TestInstallUsesAnEmptyDirectoryOrACheckout(t *testing.T) {
	for _, checkout := range []bool{false, true} {
		n, a := newNativeHost(t, "alice", "")
		if checkout {
			if err := os.MkdirAll(filepath.Join(a.Native.InstallDir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := (&Installer{UI: ui.NewPlain(&bytes.Buffer{})}).cloneOrPullNative(context.Background(), a, "alice"); err != nil {
			t.Fatal(err)
		}
		if len(n.chowns) != 1 || len(n.cmds) != 1 {
			t.Fatalf("checkout %v: %v %v", checkout, n.chowns, n.ran)
		}
	}
}
