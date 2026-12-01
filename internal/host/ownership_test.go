package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func withTree(t *testing.T) (string, *[]string) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	var ran []string
	origRoot, origUID, origRun := treeRoot, trustedUID, runPrivileged
	treeRoot, trustedUID = root, uint32(os.Geteuid())
	runPrivileged = func(_ context.Context, name string, args ...string) error {
		ran = append(ran, name+" "+strings.Join(args, " "))
		if name == "mkdir" {
			return os.Mkdir(filepath.Join(root, args[len(args)-1]), 0o755)
		}
		return nil
	}
	t.Cleanup(func() { treeRoot, trustedUID, runPrivileged = origRoot, origUID, origRun })
	return root, &ran
}

func mkdirMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestSystemPaths(t *testing.T) {
	for _, p := range []string{"/", "/etc", "/etc/ssl", "/usr", "/usr/local/x", "/var", "/var/lib", "/home", "/home/alice", "/opt", "/srv", "/root/x", "/proc/1", "/run/x", "/var/run/x", "/var/spool/cron", "/nix/x", "/snap/x", "/var/lib/docker/x", "/var/lib/containerd", "/var/lib/sudo/x", "/var/lib/private/x", "/var/lib/kubelet/x"} {
		if !SystemPath(p) {
			t.Errorf("%s must be refused", p)
		}
	}
	for _, p := range []string{"/opt/traefik-manager", "/var/lib/traefik-manager", "/etc/traefik", "/etc/traefik/dynamic", "/var/lib/traefik", "/var/log/traefik", "/srv/tm", "/home/alice/tm"} {
		if SystemPath(p) {
			t.Errorf("%s must be accepted", p)
		}
	}
}

func TestCreateOwnedDirOnlyOwnsWhatItCreates(t *testing.T) {
	root, ran := withTree(t)
	acct := Account{Name: "x", UID: 61, GID: 62}
	if err := CreateOwnedDir(context.Background(), "/data/sub/tm", acct); err != nil {
		t.Fatal(err)
	}
	want := "mkdir -m 0755 -- /data|mkdir -m 0755 -- /data/sub|mkdir -m 0755 -- /data/sub/tm|chown -h -- 61:62 /data/sub/tm"
	if got := strings.Join(*ran, "|"); got != want {
		t.Fatalf("ran %s", got)
	}
	*ran = nil
	if err := CreateOwnedDir(context.Background(), "/data/sub/tm", acct); err == nil {
		t.Error("an existing directory must be refused")
	}
	mkdirMode(t, filepath.Join(root, "open"), 0o777)
	mkdirMode(t, filepath.Join(root, "group"), 0o775)
	mkdirMode(t, filepath.Join(root, "var/log"), 0o777)
	if err := os.Symlink(filepath.Join(root, "data"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/open/tm", "/group/tm", "/link/tm", "/link/a/b", "/var/log/x", "relative", "/data/../data/x", "/etc", "/data//x"} {
		if err := CreateOwnedDir(context.Background(), p, acct); err == nil {
			t.Errorf("%s must be refused", p)
		}
	}
	mkdirMode(t, filepath.Join(root, "var/log"), 0o775)
	if err := CheckNewDir("/var/log/traefik"); err != nil {
		t.Errorf("the log directory may be group writable: %v", err)
	}
	trustedUID++
	if err := CheckNewDir("/data/new"); err == nil {
		t.Error("a parent of another owner must be refused")
	}
	for _, line := range *ran {
		if strings.HasPrefix(line, "chown") {
			t.Errorf("ran %s", line)
		}
	}
}

func TestReadRegular(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o640); err != nil {
		t.Fatal(err)
	}
	if data, mode, err := ReadRegular(file); err != nil || string(data) != "x" || mode != 0o640 {
		t.Fatalf("%q %v %v", data, mode, err)
	}
	link, hard, fifo := filepath.Join(dir, "link"), filepath.Join(dir, "hard"), filepath.Join(dir, "fifo")
	if err := errors.Join(os.Symlink(file, link), syscall.Mkfifo(fifo, 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{link, fifo, dir} {
		if _, _, err := ReadRegular(p); err == nil {
			t.Errorf("%s must be refused", p)
		}
	}
	if err := os.Link(file, hard); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadRegular(hard); err == nil {
		t.Error("a file with two names must be refused")
	}
}
