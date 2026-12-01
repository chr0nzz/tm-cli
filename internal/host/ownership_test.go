package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type ownRecord struct {
	root  string
	paths []string
}

func withTree(t *testing.T) *ownRecord {
	t.Helper()
	r := &ownRecord{root: t.TempDir()}
	if err := os.Chmod(r.root, 0o755); err != nil {
		t.Fatal(err)
	}
	origRoot, origUID, origChown := treeRoot, trustedUID, chownFd
	treeRoot, trustedUID = r.root, uint32(os.Geteuid())
	chownFd = func(fd, uid, gid int) error {
		p, err := os.Readlink("/proc/self/fd/" + ID(uint32(fd)))
		r.paths = append(r.paths, strings.TrimPrefix(p, r.root))
		return err
	}
	t.Cleanup(func() { treeRoot, trustedUID, chownFd = origRoot, origUID, origChown })
	return r
}

func (r *ownRecord) mkdir(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(r.root, path)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func (r *ownRecord) file(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.root, path), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSystemPaths(t *testing.T) {
	for _, p := range []string{"/", "/etc", "/etc/ssl", "/usr", "/usr/bin", "/usr/share/x", "/var", "/var/lib", "/home", "/home/alice", "/opt", "/srv", "/root/x", "/proc/1", "/var/lib/docker/x"} {
		if !SystemPath(p) {
			t.Errorf("%s must be refused", p)
		}
	}
	for _, p := range []string{"/opt/traefik-manager", "/var/lib/traefik-manager", "/etc/traefik", "/etc/traefik/dynamic", "/var/lib/traefik", "/var/log/traefik", "/srv/tm", "/home/alice/tm", "/usr/local/traefik-manager"} {
		if SystemPath(p) {
			t.Errorf("%s must be accepted", p)
		}
	}
}

func TestEnsureOwnedDir(t *testing.T) {
	r := withTree(t)
	me := uint32(os.Geteuid())
	if err := EnsureOwnedDir("/data/sub/tm", me+1, me+1); err != nil {
		t.Fatal(err)
	}
	if len(r.paths) != 1 || r.paths[0] != "/data/sub/tm" {
		t.Fatalf("only the directory itself changes owner: %v", r.paths)
	}
	r.file(t, "data/sub/tm/f")
	if err := EnsureOwnedDir("/data/sub/tm", me+1, me+1); err == nil {
		t.Error("a directory with files of another owner must be refused")
	}
	if err := EnsureOwnedDir("/data/sub/tm", me, me); err != nil {
		t.Errorf("a directory the user already owns is fine: %v", err)
	}
	r.mkdir(t, "open", 0o777)
	r.mkdir(t, "group", 0o775)
	if err := os.Symlink(filepath.Join(r.root, "data"), filepath.Join(r.root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(r.root, "data"), filepath.Join(r.root, "data/final")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/open/tm", "/group/tm", "/link/tm", "/data/final", "relative", "/data/../data/x", "/etc", "/data//x"} {
		if err := EnsureOwnedDir(p, me+1, me+1); err == nil {
			t.Errorf("%s must be refused", p)
		}
	}
	r.mkdir(t, "var/log", 0o775)
	if err := EnsureOwnedDir("/var/log/traefik", me+1, me+1); err != nil {
		t.Errorf("the log directory may be group writable: %v", err)
	}
	if _, err := OwnTree("/var/log/traefik", me+1, me+1, []uint32{me}); err == nil {
		t.Error("trees in the log directory must be refused")
	}
	r.mkdir(t, "var/log", 0o777)
	if err := EnsureOwnedDir("/var/log/other", me+1, me+1); err == nil {
		t.Error("a world writable log directory must be refused")
	}
	r.paths = r.paths[:1]
	trustedUID = me + 5
	if err := EnsureOwnedDir("/data/new", me+1, me+1); err == nil {
		t.Error("a parent of another owner must be refused")
	}
	if len(r.paths) != 1 {
		t.Fatalf("no other change expected: %v", r.paths)
	}
}

func TestOwnTreeStaysInsideAndSkipsLinks(t *testing.T) {
	r := withTree(t)
	me := uint32(os.Geteuid())
	r.mkdir(t, "data/tree/sub", 0o755)
	r.mkdir(t, "outside", 0o755)
	r.file(t, "outside/secret")
	r.file(t, "data/tree/sub/plain")
	if err := os.Link(filepath.Join(r.root, "outside/secret"), filepath.Join(r.root, "data/tree/hard")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../outside", filepath.Join(r.root, "data/tree/dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../outside/secret", filepath.Join(r.root, "data/tree/filelink")); err != nil {
		t.Fatal(err)
	}
	skipped, err := OwnTree("/data/tree", me+1, me+1, []uint32{me})
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 3 {
		t.Errorf("skipped = %d, want 3", skipped)
	}
	if got := strings.Join(r.paths, " "); got != "/data/tree/sub/plain /data/tree/sub /data/tree" {
		t.Errorf("changed %s", got)
	}
	r.paths = nil
	if skipped, err := OwnTree("/data/tree", me+1, me+1, []uint32{me + 9}); err != nil || skipped != 1 || len(r.paths) != 0 {
		t.Errorf("a tree of another owner must be left alone: %d %v %v", skipped, err, r.paths)
	}
	if err := os.Symlink(filepath.Join(r.root, "outside"), filepath.Join(r.root, "data/treelink")); err != nil {
		t.Fatal(err)
	}
	if _, err := OwnTree("/data/treelink/secret", me+1, me+1, []uint32{me}); err == nil {
		t.Error("a symbolic link in the path must be refused")
	}
	if _, err := OwnTree("/data/treelink", me+1, me+1, []uint32{me}); err != nil || len(r.paths) != 0 {
		t.Errorf("a symbolic link itself is skipped: %v %v", err, r.paths)
	}
}

func TestRenameDir(t *testing.T) {
	r := withTree(t)
	r.mkdir(t, "data/tm", 0o755)
	r.mkdir(t, "data/taken", 0o755)
	r.mkdir(t, "open", 0o777)
	r.mkdir(t, "open/tm", 0o755)
	for _, bad := range [][2]string{{"/data/tm", "taken"}, {"/data/tm", "../x"}, {"/data/tm", ".x"}, {"/open/tm", "old"}, {"/data/missing", "old"}} {
		if err := RenameDir(bad[0], bad[1]); err == nil {
			t.Errorf("%v must be refused", bad)
		}
	}
	if err := RenameDir("/data/tm", "tm.old"); err != nil {
		t.Fatal(err)
	}
	if !Exists(filepath.Join(r.root, "data/tm.old")) {
		t.Error("not renamed")
	}
}

func TestRunOwnNeedsRootAndAKnownRequest(t *testing.T) {
	orig := geteuid
	t.Cleanup(func() { geteuid = orig })
	geteuid = func() int { return 1000 }
	if _, err := RunOwn([]string{"ensure", "/opt/x", "1", "1"}); err == nil {
		t.Error("root is required")
	}
	geteuid = func() int { return 0 }
	for _, args := range [][]string{{}, {"ensure", "/opt/x"}, {"tree", "/opt/x", "a", "b"}, {"other", "/opt/x", "1", "1"}} {
		if _, err := RunOwn(args); err == nil {
			t.Errorf("%v must be refused", args)
		}
	}
}
