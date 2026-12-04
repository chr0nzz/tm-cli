package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

func savedInstall(t *testing.T, mode answers.Mode, dir string) *State {
	t.Helper()
	a := answers.Defaults(mode)
	a.Dir = dir
	a.Domain = "example.com"
	a.TLS.Email = "me@example.com"
	a.Finalize()
	st := New(a, "1.12.0", "docker compose")
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestResolveFlagWithState(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	savedInstall(t, answers.ModeFull, dir)
	t.Chdir(t.TempDir())
	st, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Dir != dir || st.Mode != answers.ModeFull {
		t.Fatalf("resolved wrong install: %+v", st)
	}
}

func TestResolveFlagAdoptsCompose(t *testing.T) {
	isolate(t)
	dir := copyFixture(t, "tm-docker")
	t.Chdir(t.TempDir())
	st, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Adopted || st.Mode != answers.ModeTMDocker || st.Dir != dir {
		t.Fatalf("expected adoption of %s, got %+v", dir, st)
	}
	if _, err := os.Stat(filepath.Join(dir, ".tm", "state.yml")); err == nil {
		t.Fatal("resolving must not write state into the user's directory")
	}
	again, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again.Path != st.Path {
		t.Fatalf("second resolve did not load the saved state: %s", again.Path)
	}
}

func TestResolveFlagErrors(t *testing.T) {
	isolate(t)
	empty := t.TempDir()
	_, err := Resolve(empty)
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), empty) || !strings.Contains(err.Error(), "docker-compose.yml") {
		t.Fatalf("expected descriptive not found error, got %v", err)
	}
	foreign := copyFixture(t, "not-adoptable")
	_, err = Resolve(foreign)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign compose must be reported as not found, got %v", err)
	}
	missing := filepath.Join(empty, "nope")
	_, err = Resolve(missing)
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("expected missing dir error, got %v", err)
	}
}

func TestResolveTMDirEnv(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	savedInstall(t, answers.ModeFull, dir)
	t.Chdir(t.TempDir())
	t.Setenv("TM_DIR", dir)
	st, err := Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if st.Dir != dir {
		t.Fatalf("TM_DIR ignored: %s", st.Dir)
	}
	other := t.TempDir()
	savedInstall(t, answers.ModeTMDocker, other)
	st, err = Resolve(other)
	if err != nil {
		t.Fatal(err)
	}
	if st.Dir != other {
		t.Fatalf("--dir must win over TM_DIR: %s", st.Dir)
	}
}

func TestResolveCwdState(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	savedInstall(t, answers.ModeFull, dir)
	other := t.TempDir()
	savedInstall(t, answers.ModeTMDocker, other)
	t.Chdir(dir)
	st, err := Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if st.Dir != dir {
		t.Fatalf("cwd state must win over the registry: %s", st.Dir)
	}
}

func TestResolveCwdAdopt(t *testing.T) {
	isolate(t)
	savedInstall(t, answers.ModeFull, t.TempDir())
	dir := copyFixture(t, "agent-docker")
	t.Chdir(dir)
	st, err := Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Adopted || st.Mode != answers.ModeAgentDocker || st.Dir != dir {
		t.Fatalf("cwd compose must be adopted before consulting the registry: %+v", st)
	}
}

func TestResolveRegistrySingle(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	savedInstall(t, answers.ModeFull, dir)
	t.Chdir(t.TempDir())
	st, err := Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if st.Dir != dir {
		t.Fatalf("single registry entry not used: %s", st.Dir)
	}
}

func TestResolveRegistryAmbiguous(t *testing.T) {
	isolate(t)
	a := t.TempDir()
	b := t.TempDir()
	savedInstall(t, answers.ModeFull, a)
	savedInstall(t, answers.ModeTMDocker, b)
	t.Chdir(t.TempDir())
	_, err := Resolve("")
	if !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("expected ErrAmbiguous, got %v", err)
	}
	var amb *AmbiguousError
	if !errors.As(err, &amb) || len(amb.Candidates) != 2 {
		t.Fatalf("expected two candidates, got %v", err)
	}
	if amb.Candidates[0].Mode != answers.ModeFull || amb.Candidates[0].Dir != a || amb.Candidates[1].Mode != answers.ModeTMDocker || amb.Candidates[1].Dir != b {
		t.Fatalf("candidates wrong: %+v", amb.Candidates)
	}
	msg := err.Error()
	for _, want := range []string{"--dir", filepath.Join(a, ".tm", "state.yml"), filepath.Join(b, ".tm", "state.yml"), "full", "tm-docker"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error text missing %q:\n%s", want, msg)
		}
	}
}

func TestResolveRegistryPrunesBeforeDeciding(t *testing.T) {
	isolate(t)
	a := t.TempDir()
	b := t.TempDir()
	savedInstall(t, answers.ModeFull, a)
	gone := savedInstall(t, answers.ModeTMDocker, b)
	if err := os.RemoveAll(filepath.Join(b, ".tm")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	st, err := Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if st.Dir != a {
		t.Fatalf("stale entry %s should have been pruned, got %s", gone.Path, st.Dir)
	}
}

func TestResolveNothing(t *testing.T) {
	isolate(t)
	t.Chdir(t.TempDir())
	_, err := Resolve("")
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "tm install") || !strings.Contains(err.Error(), "--dir") {
		t.Fatalf("expected guidance, got %v", err)
	}
}

func savedNativeInDir(t *testing.T, dir string) *State {
	t.Helper()
	orig := nativeStatePath
	t.Cleanup(func() { nativeStatePath = orig })
	nativeStatePath = filepath.Join(t.TempDir(), "etc", "traefik-manager", "tm-state.yml")
	a := answers.Defaults(answers.ModeFullNative)
	a.Native.InstallDir = dir
	a.Domain = "example.com"
	a.TLS.Email = "me@example.com"
	a.Finalize()
	st := New(a, "1.15.0", "")
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestResolveNeverAdoptsComposeOverASystemInstall(t *testing.T) {
	for _, agent := range []bool{false, true} {
		unitSandbox(t)
		dir := copyFixture(t, "tm-docker")
		chmodPath(t, dir, 0o755)
		mode, p := answers.ModeTMNative, nativeStatePath
		if agent {
			mode, p = answers.ModeAgentBinary, agentBinaryStatePath
		}
		savedSystem(t, mode, nil)
		for _, resolve := range []string{dir, ""} {
			t.Run(string(mode)+resolve, func(t *testing.T) {
				t.Chdir(dir)
				if st, err := Resolve(resolve); err != nil || st.Mode != answers.ModeTMDocker {
					t.Fatalf("another directory must stay adoptable: %v", err)
				}
				chmodPath(t, p, 0o666)
				defer chmodPath(t, p, 0o644)
				if st, err := Resolve(resolve); err == nil || !strings.Contains(err.Error(), p) {
					t.Errorf("must be refused, got state=%v err=%v", st != nil, err)
				}
			})
		}
	}
}

func TestResolveUsesTheUnitOfAnInstallDirWithoutState(t *testing.T) {
	unitSandbox(t)
	dir := copyFixture(t, "tm-docker")
	chmodPath(t, dir, 0o755)
	other := copyFixture(t, "tm-docker")
	installUnit(t, "traefik-manager.service", nativeUnitPath)
	unit, err := os.ReadFile(nativeUnitPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeUnitPath, []byte(strings.ReplaceAll(string(unit), "/opt/traefik-manager", dir)), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, resolve := range []string{dir, ""} {
		if st, err := Resolve(resolve); err != nil || st.Mode != answers.ModeTMNative || st.Dir != dir {
			t.Errorf("Resolve(%q): %+v %v", resolve, st, err)
		}
	}
	if st, err := Resolve(other); err != nil || st.Mode != answers.ModeTMDocker {
		t.Errorf("another directory: %v", err)
	}
}

func TestResolveKeepsTheRecordedStateOfAMatchingUnit(t *testing.T) {
	unitSandbox(t)
	dir := copyFixture(t, "tm-docker")
	installUnit(t, "traefik-manager.service", nativeUnitPath)
	unit, err := os.ReadFile(nativeUnitPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeUnitPath, []byte(strings.ReplaceAll(string(unit), "/opt/traefik-manager", dir)), 0o644); err != nil {
		t.Fatal(err)
	}
	saved := savedSystem(t, answers.ModeTMNative, func(st *State) {
		st.Answers.Native.Port = "5999"
		st.Dir = "/srv/other"
	})
	t.Chdir(t.TempDir())
	if st, err := Resolve(dir); err == nil || !strings.Contains(err.Error(), "/srv/other") || !strings.Contains(err.Error(), dir) {
		t.Fatalf("another recorded directory must be refused: %v %v", st != nil, err)
	}
	saved.Dir = dir + "/"
	if err := saved.Save(); err != nil {
		t.Fatal(err)
	}
	if st, err := Resolve(dir); err != nil || st.Adopted || st.Answers.Native.Port != "5999" {
		t.Fatalf("the recorded state must be used: %+v %v", st, err)
	}
	if err := errors.Join(os.Remove(nativeStatePath), os.Symlink("/nowhere", nativeStatePath)); err != nil {
		t.Fatal(err)
	}
	if st, err := Resolve(dir); err == nil || !strings.Contains(err.Error(), nativeStatePath) {
		t.Fatalf("a dangling state must be refused: %v %v", st != nil, err)
	}
}

func TestResolveAgentUnitMatchesNoDirectory(t *testing.T) {
	unitSandbox(t)
	dir := copyFixture(t, "tm-docker")
	chmodPath(t, dir, 0o755)
	installUnit(t, "tma.service", agentUnitPath)
	t.Chdir(dir)
	for _, resolve := range []string{dir, ""} {
		if st, err := Resolve(resolve); err != nil || st.Mode != answers.ModeTMDocker {
			t.Errorf("Resolve(%q): %+v %v", resolve, st, err)
		}
	}
	if err := errors.Join(os.Remove(agentUnitPath), os.Mkdir(nativeUnitPath, 0o755)); err != nil {
		t.Fatal(err)
	}
	if st, err := Resolve(dir); err == nil {
		t.Errorf("a unit that cannot be read must be an error, got %+v", st)
	}
}

func TestResolveKeepsTheCheckedCurrentDirectory(t *testing.T) {
	isolate(t)
	dir := copyFixture(t, "tm-docker")
	chmodPath(t, dir, 0o755)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	t.Chdir(link)
	if st, err := Resolve(""); err != nil || st.Dir != dir {
		t.Fatalf("the install must not keep the link: %+v %v", st, err)
	}
}

func TestLoadChecksTheAgentState(t *testing.T) {
	unitSandbox(t)
	st := savedSystem(t, answers.ModeAgentBinary, nil)
	if _, err := Load(st.Path); err != nil {
		t.Fatal(err)
	}
	chmodPath(t, st.Path, 0o666)
	if _, err := Load(st.Path); err == nil {
		t.Fatal("a state others can write must be refused")
	}
}

func TestResolveNativeInstallDirIsNotAdopted(t *testing.T) {
	isolate(t)
	dir := copyFixture(t, "tm-docker")
	native := savedNativeInDir(t, dir)
	t.Chdir(t.TempDir())
	st, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != answers.ModeFullNative || st.Path != native.Path || st.Adopted {
		t.Fatalf("--dir on the native install dir must load the native state, got %s %s adopted=%v", st.Mode, st.Path, st.Adopted)
	}
	t.Chdir(dir)
	st, err = Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != answers.ModeFullNative || st.Path != native.Path {
		t.Fatalf("running inside the native install dir must load the native state, got %s %s", st.Mode, st.Path)
	}
}

func TestResolveNativeStateWithoutRegistry(t *testing.T) {
	isolate(t)
	dir := copyFixture(t, "tm-docker")
	native := savedNativeInDir(t, dir)
	if err := os.WriteFile(os.Getenv("TM_REGISTRY"), []byte("installs: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Path != native.Path {
		t.Fatalf("the native state file must be found even when the registry does not list it, got %s", st.Path)
	}
}

func TestResolveNativeWinsOverStaleAdoptedState(t *testing.T) {
	isolate(t)
	dir := copyFixture(t, "tm-docker")
	adopted, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := adopted.Save(); err != nil {
		t.Fatal(err)
	}
	native := savedNativeInDir(t, dir)
	st, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Path != native.Path {
		t.Fatalf("a stale adopted state in the native install dir must not win, got %s %s", st.Mode, st.Path)
	}
}

func TestResolveOwnStateBeatsNativeWithSameDir(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	own := savedInstall(t, answers.ModeFull, dir)
	savedNativeInDir(t, dir)
	st, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Path != own.Path {
		t.Fatalf("a state tm wrote into the dir itself must still win, got %s", st.Path)
	}
}

func savedSystem(t *testing.T, mode answers.Mode, edit func(*State)) *State {
	t.Helper()
	a := answers.Defaults(mode)
	a.Finalize()
	st := New(a, "1.16.0", "")
	if edit != nil {
		edit(st)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if err := Unregister(st.Path); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestResolveReadsTheRecordedStateWithoutRegistry(t *testing.T) {
	unitSandbox(t)
	installUnit(t, "traefik-manager.service", nativeUnitPath)
	t.Chdir(t.TempDir())
	record := func(st *State) {
		st.Answers.Native.Port = "5055"
		st.Traefik = &NativeTraefik{Binary: "/usr/local/bin/traefik", Unit: "traefik", Pin: "v3.8"}
		st.Own("/etc/x", []byte("x"))
	}
	savedSystem(t, answers.ModeTMNative, record)
	check := func(adopted bool) {
		t.Helper()
		st, err := Resolve("")
		if err != nil {
			t.Fatal(err)
		}
		if st.Adopted != adopted || st.Answers.Native.Port != "5055" || st.Traefik == nil || st.Traefik.Pin != "v3.8" || st.OwnedFiles["/etc/x"] == "" {
			t.Fatalf("adopted=%v port=%s traefik=%+v owned=%v", st.Adopted, st.Answers.Native.Port, st.Traefik, st.OwnedFiles)
		}
	}
	check(false)
	if err := os.Remove(nativeUnitPath); err != nil {
		t.Fatal(err)
	}
	check(false)
	savedSystem(t, answers.ModeTMNative, func(st *State) {
		record(st)
		st.Adopted = true
	})
	check(true)
}

func TestResolveNeverAdoptsOverAStateItCannotUse(t *testing.T) {
	unitSandbox(t)
	installUnit(t, "traefik-manager.service", nativeUnitPath)
	t.Chdir(t.TempDir())
	savedSystem(t, answers.ModeTMNative, nil)
	good, err := os.ReadFile(nativeStatePath)
	if err != nil {
		t.Fatal(err)
	}
	refused := func(name string) {
		t.Helper()
		if st, err := Resolve(""); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%s: must be refused, got state=%v err=%v", name, st != nil, err)
		}
	}
	dir := filepath.Dir(nativeStatePath)
	chmod := func(path string, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	chmod(nativeStatePath, 0o646)
	refused("writable by others")
	chmod(nativeStatePath, 0o644)
	chmod(dir, 0o757)
	refused("directory writable by others")
	chmod(dir, 0o755)
	if os.Geteuid() != 0 {
		chmod(nativeStatePath, 0)
		refused("unreadable")
		chmod(nativeStatePath, 0o644)
	}
	for name, data := range map[string]string{"invalid": "a: [", "empty": "", "other version": "version: 99\n"} {
		writeTemp(t, dir, "tm-state.yml", data)
		refused(name)
	}
	if err := os.Remove(nativeStatePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(writeTemp(t, t.TempDir(), "s.yml", string(good)), nativeStatePath); err != nil {
		t.Fatal(err)
	}
	refused("link")
	if err := errors.Join(os.Remove(nativeStatePath), os.Symlink("/nowhere", nativeStatePath)); err != nil {
		t.Fatal(err)
	}
	refused("dangling link")
}

func TestResolveSystemStatesOfBothKinds(t *testing.T) {
	unitSandbox(t)
	testdata, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	agent := savedSystem(t, answers.ModeAgentBinary, nil)
	st, err := Resolve("")
	if err != nil || st.Path != agent.Path {
		t.Fatalf("agent state: %+v %v", st, err)
	}
	t.Chdir(testdata)
	installUnit(t, "traefik-manager.service", nativeUnitPath)
	t.Chdir(t.TempDir())
	st, err = Resolve("")
	if err != nil || !st.Adopted || st.Mode != answers.ModeTMNative {
		t.Fatalf("a native unit without state stays adopted: %+v %v", st, err)
	}
	savedSystem(t, answers.ModeTMNative, nil)
	var amb *AmbiguousError
	if _, err := Resolve(""); !errors.As(err, &amb) || len(amb.Candidates) != 2 {
		t.Fatalf("both states must be listed, got %v", err)
	}
}

func chmodPath(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func linkTo(t *testing.T, path string) {
	t.Helper()
	moved := filepath.Join(t.TempDir(), "moved")
	if err := errors.Join(os.Rename(path, moved), os.Symlink(moved, path)); err != nil {
		t.Fatal(err)
	}
}

func TestResolveOnlyUsesATrustedCurrentDirectory(t *testing.T) {
	compose := func(t *testing.T) string { return copyFixture(t, "tm-docker") }
	foreign := func(t *testing.T) string { return copyFixture(t, "not-adoptable") }
	recorded := func(t *testing.T) string {
		dir := t.TempDir()
		savedInstall(t, answers.ModeFull, dir)
		return dir
	}
	cases := []struct {
		name  string
		setup func(*testing.T) string
		path  string
		link  bool
		mode  os.FileMode
	}{
		{"directory with a state", recorded, "", false, 0o757},
		{"tm directory", recorded, ".tm", false, 0o757},
		{"tm directory link", recorded, ".tm", true, 0},
		{"state file", recorded, ".tm/state.yml", false, 0o646},
		{"state link", recorded, ".tm/state.yml", true, 0},
		{"directory with a compose file", compose, "", false, 0o757},
		{"compose file", compose, composeFileName, false, 0o646},
		{"compose link", compose, composeFileName, true, 0},
		{"compose file of something else", foreign, composeFileName, false, 0o646},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			isolate(t)
			savedInstall(t, answers.ModeTMDocker, t.TempDir())
			dir := c.setup(t)
			chmodPath(t, dir, 0o755)
			if c.name != "compose file of something else" {
				t.Chdir(dir)
				if st, err := Resolve(""); err != nil || st.Dir != dir {
					t.Fatalf("the directory must be usable first: %v", err)
				}
				t.Chdir("/")
			}
			p := filepath.Join(dir, c.path)
			if c.link {
				linkTo(t, p)
			} else {
				chmodPath(t, p, c.mode)
			}
			t.Chdir(dir)
			st, err := Resolve("")
			if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrAmbiguous) {
				t.Fatalf("must be refused, got state=%v err=%v", st != nil, err)
			}
			if !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "--dir "+dir) {
				t.Errorf("error = %v", err)
			}
			if c.name == "compose file of something else" {
				return
			}
			if st, err := Resolve(dir); err != nil || st.Dir != dir {
				t.Errorf("--dir must keep working: %v", err)
			}
			t.Setenv("TM_DIR", dir)
			if st, err := Resolve(""); err != nil || st.Dir != dir {
				t.Errorf("TM_DIR must keep working: %v", err)
			}
		})
	}
}

func TestResolveNativeInstallDirNeedsNoTrustedCompose(t *testing.T) {
	isolate(t)
	dir := copyFixture(t, "tm-docker")
	native := savedNativeInDir(t, dir)
	chmodPath(t, filepath.Join(dir, composeFileName), 0o646)
	t.Chdir(dir)
	if st, err := Resolve(""); err != nil || st.Path != native.Path {
		t.Fatalf("the native state must be used: %v", err)
	}
}

func TestLoadRefusesAnotherInstallDirectory(t *testing.T) {
	isolate(t)
	dir, other := t.TempDir(), t.TempDir()
	st := savedInstall(t, answers.ModeFull, dir)
	data, err := os.ReadFile(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	moved := writeTemp(t, other, ".tm/state.yml", string(data))
	for _, resolve := range []string{other, ""} {
		t.Chdir(other)
		if _, err := Resolve(resolve); err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), moved) {
			t.Fatalf("Resolve(%q): %v", resolve, err)
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if st, err := Resolve(link); err != nil || st.Dir != dir {
		t.Fatalf("a link to the install directory must keep working: %v", err)
	}
	t.Chdir(link)
	if st, err := Resolve(""); err != nil || st.Dir != dir {
		t.Fatalf("a current directory reached through a link must keep working: %v", err)
	}
}
