package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

var (
	treeRoot             = "/"
	trustedUID    uint32 = 0
	runPrivileged        = func(ctx context.Context, name string, args ...string) error {
		return Run(Privileged(ctx, name, args...))
	}
)

var systemDirs = map[string]bool{
	"/": true, "/media": true, "/mnt": true, "/opt": true, "/srv": true, "/tmp": true, "/var": true, "/var/lib": true, "/var/local": true, "/var/log": true, "/var/opt": true, "/var/tmp": true, "/var/www": true,
}

var systemTrees = []string{"/bin", "/boot", "/dev", "/lib", "/lib32", "/lib64", "/libx32", "/nix", "/proc", "/root", "/run", "/sbin", "/snap", "/sys", "/usr",
	"/var/backups", "/var/cache", "/var/lock", "/var/mail", "/var/run", "/var/spool",
	"/var/lib/containerd", "/var/lib/docker", "/var/lib/dpkg", "/var/lib/kubelet", "/var/lib/private", "/var/lib/sudo", "/var/lib/systemd"}

func SystemPath(path string) bool {
	if systemDirs[path] || path == "/home" || filepath.Dir(path) == "/home" || path == "/etc" {
		return true
	}
	if strings.HasPrefix(path, "/etc/") {
		return path != "/etc/traefik" && !strings.HasPrefix(path, "/etc/traefik/")
	}
	for _, t := range systemTrees {
		if path == t || strings.HasPrefix(path, t+"/") {
			return true
		}
	}
	return false
}

func missingParents(path string) ([]string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("%q is not a clean absolute path", path)
	}
	if SystemPath(path) {
		return nil, fmt.Errorf("%s is a system directory", path)
	}
	var missing []string
	at := "/"
	for _, part := range strings.Split(strings.TrimPrefix(filepath.Dir(path), "/"), "/") {
		if err := trustedDir(at); errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, at)
		} else if err != nil {
			return nil, err
		}
		at = filepath.Join(at, part)
	}
	if err := trustedDir(at); errors.Is(err, fs.ErrNotExist) {
		missing = append(missing, at)
	} else if err != nil {
		return nil, err
	}
	return missing, nil
}

func trustedDir(at string) error {
	fi, err := os.Lstat(filepath.Join(treeRoot, at))
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a real directory, use a path without symbolic links", at)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	writable := fs.FileMode(0o022)
	if at == "/var/log" {
		writable = 0o002
	}
	if !ok || st.Uid != trustedUID || fi.Mode().Perm()&writable != 0 {
		return fmt.Errorf("%s must belong to root and not be writable by others", at)
	}
	return nil
}

func CheckNewDir(path string) error {
	_, err := missingParents(path)
	return err
}

func CreateOwnedDir(ctx context.Context, path string, acct Account) error {
	missing, err := missingParents(path)
	if err != nil {
		return err
	}
	for _, p := range append(missing, path) {
		if err := runPrivileged(ctx, "mkdir", "-m", "0755", "--", p); err != nil {
			return fmt.Errorf("create %s: %w", p, err)
		}
	}
	return runPrivileged(ctx, "chown", "-h", "--", ID(acct.UID)+":"+ID(acct.GID), path)
}

func ReadRegular(path string) ([]byte, fs.FileMode, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.Mode().IsRegular() || st.Nlink != 1 {
		return nil, 0, fmt.Errorf("%s is not a plain file", path)
	}
	data, err := io.ReadAll(f)
	return data, fi.Mode().Perm(), err
}

func ID(n uint32) string { return strconv.FormatUint(uint64(n), 10) }
