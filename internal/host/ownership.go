package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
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

func CheckTrusted(path string, dir bool) error {
	return checkTrusted(path, dir, -1)
}

func CheckTrustedLike(path, ref string) error {
	fi, err := os.Lstat(ref)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s has no owner", ref)
	}
	return checkTrusted(path, false, int64(st.Uid))
}

func checkTrusted(path string, dir bool, alsoUID int64) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || dir && !fi.IsDir() || !dir && !fi.Mode().IsRegular() {
		kind := "file"
		if dir {
			kind = "directory"
		}
		return fmt.Errorf("%s is not a regular %s", path, kind)
	}
	if st.Uid != 0 && int(st.Uid) != geteuid() && int64(st.Uid) != alsoUID {
		owner := "uid " + ID(st.Uid)
		if acct, err := LookupAccountID(ID(st.Uid)); err == nil {
			owner = acct.Name
		}
		return fmt.Errorf("%s belongs to %s", path, owner)
	}
	perm := fi.Mode().Perm()
	if perm&0o002 != 0 || perm&0o020 != 0 && (hasACL(path) || !privateGroup(ID(st.Uid), st.Gid)) {
		return fmt.Errorf("%s can be changed by other users", path)
	}
	return nil
}

func CheckRootOnly(path string, dir bool) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || dir && !fi.IsDir() || !dir && !fi.Mode().IsRegular() {
		kind := "file"
		if dir {
			kind = "directory"
		}
		return fmt.Errorf("%s is not a regular %s", path, kind)
	}
	if st.Uid != trustedUID {
		owner := "uid " + ID(st.Uid)
		if acct, err := LookupAccountID(ID(st.Uid)); err == nil {
			owner = acct.Name
		}
		return fmt.Errorf("%s belongs to %s, not root", path, owner)
	}
	if fi.Mode().Perm()&0o022 != 0 || hasACL(path) {
		return fmt.Errorf("%s can be changed by users other than root", path)
	}
	return nil
}

var getxattr = syscall.Getxattr

func hasACL(path string) bool {
	n, err := getxattr(path, "system.posix_acl_access", nil)
	return n > 0 || err != nil && !errors.Is(err, syscall.ENODATA) && !errors.Is(err, syscall.ENOTSUP)
}

var getent = func(args ...string) string {
	out, _ := exec.Command("getent", args...).Output()
	return strings.TrimSpace(string(out))
}

func privateGroup(uid string, gid uint32) bool {
	acct, err := LookupAccountID(uid)
	if err != nil || acct.GID != gid {
		return false
	}
	group := strings.Split(getent("group", ID(gid)), ":")
	if len(group) != 4 || group[0] != acct.Name || group[3] != "" && group[3] != acct.Name {
		return false
	}
	listed := false
	for _, line := range strings.Split(getent("passwd"), "\n") {
		f := strings.Split(line, ":")
		if len(f) < 4 || f[3] != ID(gid) {
			continue
		}
		if f[2] != uid {
			return false
		}
		listed = true
	}
	return listed
}

func ID(n uint32) string { return strconv.FormatUint(uint64(n), 10) }
