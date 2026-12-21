package host

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func otherGroup(t *testing.T) uint32 {
	t.Helper()
	groups, err := os.Getgroups()
	if err != nil {
		t.Skip(err)
	}
	for _, g := range groups {
		if g != os.Getegid() {
			return uint32(g)
		}
	}
	t.Skip("the test user has no second group")
	return 0
}

func TestWriteFileOwnedKeepsModeAndOwner(t *testing.T) {
	gid := otherGroup(t)
	path := filepath.Join(t.TempDir(), ".env")
	if err := WriteFileOwned(path, []byte("A=1\n"), 0o640, uint32(os.Geteuid()), gid); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	if fi.Mode().Perm() != 0o640 || st.Gid != gid || int(st.Uid) != os.Geteuid() {
		t.Fatalf("mode %v, owner %d:%d", fi.Mode().Perm(), st.Uid, st.Gid)
	}
	if data, _ := os.ReadFile(path); string(data) != "A=1\n" {
		t.Fatalf("content %q", data)
	}
}

func TestWriteFileOwnedReplacesASymlinkInsteadOfFollowingIt(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, ".env")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileOwned(link, []byte("A=1\n"), 0o600, uint32(os.Geteuid()), uint32(os.Getegid())); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(victim); string(data) != "keep" {
		t.Fatalf("followed the symlink: %q", data)
	}
}
