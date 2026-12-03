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

func TestCompareDebVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.6.4", "1.6.4", 0},
		{"1.6.10", "1.6.9", 1},
		{"1.6.4~rc1", "1.6.4", -1},
		{"1.6.4-1~bpo12+1", "1.6.4-1", -1},
		{"1:1.0", "2.0", 1},
		{"1.0-2", "1.0-10", -1},
		{"1.0a", "1.0", 1},
		{"1.0+b1", "1.0", 1},
		{"0001.2", "1.2", 0},
	}
	for _, c := range cases {
		if got := CompareDebVersions(c.a, c.b); got != c.want {
			t.Errorf("%s vs %s: %d, want %d", c.a, c.b, got, c.want)
		}
		if got := CompareDebVersions(c.b, c.a); got != -c.want {
			t.Errorf("%s vs %s: %d, want %d", c.b, c.a, got, -c.want)
		}
	}
}
