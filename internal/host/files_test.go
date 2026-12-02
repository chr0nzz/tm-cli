package host

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWriteAtomicNeverChangesAnotherFile(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".tm-") {
					p := filepath.Join(dir, e.Name())
					if os.Remove(p) == nil {
						os.Symlink(victim, p)
					}
				}
			}
		}
	}()
	for i := range 5000 {
		WriteAtomic(filepath.Join(dir, fmt.Sprint(i)), []byte("x"), 0o644)
		if i%50 == 49 {
			if fi, err := os.Stat(victim); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("victim = %v, %v", fi, err)
				break
			}
		}
		os.Remove(filepath.Join(dir, fmt.Sprint(i)))
	}
	close(stop)
	<-done
}

func TestMkdirAllIgnoresTheUmask(t *testing.T) {
	orig := syscall.Umask(0o077)
	defer syscall.Umask(orig)
	path := filepath.Join(t.TempDir(), "d")
	if err := MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("stat = %v, %v", fi, err)
	}
}

func TestChmodNewDirOnlyTouchesTheNewDirectory(t *testing.T) {
	root := t.TempDir()
	victim := filepath.Join(root, "victim")
	link := filepath.Join(root, "link")
	full := filepath.Join(root, "full")
	for _, d := range []string{victim, full, filepath.Join(full, "sub")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	refuse := func(path, check string) {
		t.Helper()
		if err := chmodNewDir(path, 0o755); err == nil {
			t.Errorf("%s must be refused", path)
		}
		if fi, _ := os.Stat(check); fi.Mode().Perm() != 0o700 {
			t.Errorf("%s changed to %o", check, fi.Mode().Perm())
		}
	}
	refuse(link, victim)
	refuse(full, full)
	withAccounts(t, os.Geteuid()+1)
	refuse(victim, victim)
}
