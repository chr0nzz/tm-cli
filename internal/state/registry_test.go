package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

func TestRegistryLifecycle(t *testing.T) {
	isolate(t)
	paths, err := Registry()
	if err != nil || len(paths) != 0 {
		t.Fatalf("missing registry should be empty, got %v %v", paths, err)
	}
	dir := t.TempDir()
	a := writeTemp(t, dir, "a/.tm/state.yml", "x")
	b := writeTemp(t, dir, "b/.tm/state.yml", "x")
	for _, p := range []string{a, a, b, a} {
		if err := Register(p); err != nil {
			t.Fatal(err)
		}
	}
	paths, err = Registry()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(paths, ",") != a+","+b {
		t.Fatalf("expected deduped [a b], got %v", paths)
	}
	raw, err := os.ReadFile(os.Getenv("TM_REGISTRY"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "installs:\n") || strings.Count(string(raw), a) != 1 {
		t.Fatalf("unexpected registry file:\n%s", raw)
	}
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	paths, err = Registry()
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != a {
		t.Fatalf("expected prune to drop b, got %v", paths)
	}
	raw, _ = os.ReadFile(os.Getenv("TM_REGISTRY"))
	if strings.Contains(string(raw), b) {
		t.Fatalf("prune did not rewrite the file:\n%s", raw)
	}
	if err := Unregister(a); err != nil {
		t.Fatal(err)
	}
	if err := Unregister(a); err != nil {
		t.Fatal(err)
	}
	paths, err = Registry()
	if err != nil || len(paths) != 0 {
		t.Fatalf("expected empty after unregister, got %v %v", paths, err)
	}
}

func TestRegistryRelativePathsAreAbsolute(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	t.Chdir(dir)
	writeTemp(t, dir, "state.yml", "x")
	if err := Register("state.yml"); err != nil {
		t.Fatal(err)
	}
	paths, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || !filepath.IsAbs(paths[0]) {
		t.Fatalf("expected one absolute path, got %v", paths)
	}
}

func TestRegistryCorruptFileIsIgnored(t *testing.T) {
	isolate(t)
	if err := os.WriteFile(os.Getenv("TM_REGISTRY"), []byte("installs: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	paths, err := Registry()
	if err != nil || len(paths) != 0 {
		t.Fatalf("corrupt registry must read as empty, got %v %v", paths, err)
	}
	p := writeTemp(t, t.TempDir(), "state.yml", "x")
	if err := Register(p); err != nil {
		t.Fatal(err)
	}
	paths, _ = Registry()
	if len(paths) != 1 {
		t.Fatalf("register after corrupt file failed: %v", paths)
	}
}

func TestRegistryPathDefault(t *testing.T) {
	t.Setenv("TM_REGISTRY", "")
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg")
	if got := registryPath(); got != "/tmp/xdg/tm/installs.yml" {
		t.Fatalf("unexpected default registry path %s", got)
	}
}

func TestRegistryMustBeTrusted(t *testing.T) {
	isolate(t)
	t.Chdir(t.TempDir())
	saved := savedInstall(t, answers.ModeFull, t.TempDir())
	p := os.Getenv("TM_REGISTRY")
	refused := func(name string) {
		t.Helper()
		before, _ := os.ReadFile(p)
		if _, err := Resolve(""); err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "--dir") {
			t.Errorf("%s: %v", name, err)
		}
		if st, err := Resolve(saved.Dir); err != nil || st.Save() != nil {
			t.Errorf("%s: --dir must keep working: %v", name, err)
		}
		if err := Register("/srv/other"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if after, _ := os.ReadFile(p); string(after) != string(before) {
			t.Errorf("%s: the file changed", name)
		}
	}
	chmodPath(t, p, 0o646)
	refused("writable by others")
	chmodPath(t, p, 0o644)
	linkTo(t, p)
	refused("link")
	if err := errors.Join(os.Remove(p), os.Symlink(filepath.Join(t.TempDir(), "new"), p)); err != nil {
		t.Fatal(err)
	}
	refused("dangling link")
	if target, _ := os.Readlink(p); exists(target) {
		t.Error("the link was followed")
	}
}

func TestWriteRegistryReplacesALink(t *testing.T) {
	isolate(t)
	p := os.Getenv("TM_REGISTRY")
	target := writeTemp(t, t.TempDir(), "target", "keep")
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	if err := writeRegistry([]string{"/srv/a"}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); string(data) != "keep" {
		t.Fatalf("the link was followed: %s", data)
	}
}
