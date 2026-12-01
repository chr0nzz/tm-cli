package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	oPath       = 0x200000
	atEmptyPath = 0x1000
	openDir     = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
)

var (
	treeRoot          = "/"
	trustedUID uint32 = 0
	chownFd           = func(fd, uid, gid int) error { return syscall.Fchownat(fd, "", uid, gid, atEmptyPath) }
)

var systemDirs = map[string]bool{
	"/": true, "/etc": true, "/home": true, "/media": true, "/mnt": true, "/opt": true, "/root": true, "/run": true,
	"/srv": true, "/tmp": true, "/usr": true, "/usr/local": true, "/var": true, "/var/backups": true, "/var/cache": true,
	"/var/lib": true, "/var/local": true, "/var/lock": true, "/var/log": true, "/var/mail": true, "/var/opt": true,
	"/var/run": true, "/var/spool": true, "/var/tmp": true, "/var/www": true,
}

var systemTrees = []string{"/bin", "/boot", "/dev", "/lib", "/lib32", "/lib64", "/libx32", "/proc", "/root", "/sbin", "/sys",
	"/usr/bin", "/usr/include", "/usr/lib", "/usr/lib32", "/usr/lib64", "/usr/libexec", "/usr/sbin", "/usr/share",
	"/usr/local/bin", "/usr/local/lib", "/usr/local/sbin", "/var/lib/docker", "/var/lib/systemd", "/var/lib/dpkg"}

func SystemPath(path string) bool {
	if systemDirs[path] || filepath.Dir(path) == "/home" {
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

func openParent(path string, create bool) (int, string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return -1, "", fmt.Errorf("%q is not a clean absolute path", path)
	}
	if SystemPath(path) {
		return -1, "", fmt.Errorf("%s is a system directory", path)
	}
	fd, err := syscall.Open(treeRoot, openDir, 0)
	if err != nil {
		return -1, "", fmt.Errorf("open %s: %w", treeRoot, err)
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	at := ""
	for i := 0; ; i++ {
		if err := trusted(fd, at); err != nil {
			syscall.Close(fd)
			return -1, "", err
		}
		if i == len(parts)-1 {
			return fd, parts[i], nil
		}
		at += "/" + parts[i]
		next, err := syscall.Openat(fd, parts[i], openDir, 0)
		if err == syscall.ENOENT && create {
			if err = syscall.Mkdirat(fd, parts[i], 0o755); err == nil || err == syscall.EEXIST {
				next, err = syscall.Openat(fd, parts[i], openDir, 0)
			}
		}
		syscall.Close(fd)
		if err != nil {
			if err == syscall.ELOOP || err == syscall.ENOTDIR {
				return -1, "", fmt.Errorf("%s is not a real directory, use a path without symbolic links", at)
			}
			return -1, "", fmt.Errorf("open %s: %w", at, err)
		}
		fd = next
	}
}

func trusted(fd int, at string) error {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	writable := uint32(0o022)
	if at == "/var/log" {
		writable = 0o002
	}
	if st.Uid != trustedUID || uint32(st.Mode)&writable != 0 {
		if at == "" {
			at = "/"
		}
		return fmt.Errorf("%s must belong to root and not be writable by others", at)
	}
	return nil
}

func CheckTrustedPath(path string) error {
	fd, _, err := openParent(path, false)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	if err == nil {
		syscall.Close(fd)
	}
	return err
}

func dirNames(fd int) ([]string, error) {
	dup, err := syscall.Openat(fd, ".", openDir, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "dir")
	defer f.Close()
	return f.Readdirnames(-1)
}

func EnsureOwnedDir(path string, uid, gid uint32) error {
	parent, name, err := openParent(path, true)
	if err != nil {
		return err
	}
	defer syscall.Close(parent)
	if err := syscall.Mkdirat(parent, name, 0o700); err != nil && err != syscall.EEXIST {
		return fmt.Errorf("create %s: %w", path, err)
	}
	fd, err := syscall.Openat(parent, name, openDir, 0)
	if err != nil {
		return fmt.Errorf("%s is not a real directory", path)
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Uid == uid {
		return nil
	}
	names, err := dirNames(fd)
	if err != nil {
		return err
	}
	if st.Uid != trustedUID || len(names) > 0 {
		return fmt.Errorf("%s already exists and belongs to uid %d: choose another directory, or move it away first", path, st.Uid)
	}
	if err := syscall.Fchmod(fd, 0o755); err != nil {
		return err
	}
	return chownFd(fd, int(uid), int(gid))
}

func OwnTree(path string, uid, gid uint32, from []uint32) (int, error) {
	if strings.HasPrefix(path, "/var/log/") {
		return 0, fmt.Errorf("%s is in a shared log directory", path)
	}
	parent, name, err := openParent(path, false)
	if err != nil {
		return 0, err
	}
	defer syscall.Close(parent)
	var top syscall.Stat_t
	if err := lstatAt(parent, name, &top); err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	allowed := map[uint32]bool{uid: true}
	for _, u := range from {
		allowed[u] = true
	}
	w := &ownWalk{uid: uid, gid: gid, allowed: allowed, dev: uint64(top.Dev)}
	if err := w.entry(parent, name); err != nil {
		return w.skipped, fmt.Errorf("%s: %w", path, err)
	}
	return w.skipped, nil
}

func lstatAt(parent int, name string, st *syscall.Stat_t) error {
	fd, err := syscall.Openat(parent, name, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	return syscall.Fstat(fd, st)
}

type ownWalk struct {
	uid, gid uint32
	allowed  map[uint32]bool
	dev      uint64
	skipped  int
}

func (w *ownWalk) entry(parent int, name string) error {
	fd, err := syscall.Openat(parent, name, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err == syscall.ENOENT {
		return nil
	}
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	kind := st.Mode & syscall.S_IFMT
	if uint64(st.Dev) != w.dev || !w.allowed[st.Uid] || (kind != syscall.S_IFDIR && kind != syscall.S_IFREG) || (kind == syscall.S_IFREG && st.Nlink > 1) {
		w.skipped++
		return nil
	}
	if kind == syscall.S_IFDIR {
		dir, err := syscall.Openat(fd, ".", openDir, 0)
		if err != nil {
			return err
		}
		names, err := dirNames(dir)
		for i := 0; err == nil && i < len(names); i++ {
			err = w.entry(dir, names[i])
		}
		syscall.Close(dir)
		if err != nil {
			return err
		}
	}
	if st.Uid == w.uid {
		return nil
	}
	return chownFd(fd, int(w.uid), int(w.gid))
}

func RenameDir(path, newName string) error {
	if newName != filepath.Base(newName) || strings.HasPrefix(newName, ".") {
		return fmt.Errorf("%q is not a directory name", newName)
	}
	parent, name, err := openParent(path, false)
	if err != nil {
		return err
	}
	defer syscall.Close(parent)
	var st syscall.Stat_t
	if err := lstatAt(parent, name, &st); err != nil {
		return err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return fmt.Errorf("%s is not a real directory", path)
	}
	if err := lstatAt(parent, newName, &st); err != syscall.ENOENT {
		return fmt.Errorf("%s already exists", filepath.Join(filepath.Dir(path), newName))
	}
	return syscall.Renameat(parent, name, parent, newName)
}

const OwnCommand = "internal-own"

func RunOwn(args []string) (int, error) {
	if !IsRoot() {
		return 0, errors.New("root is required")
	}
	ids := func(list []string) ([]uint32, error) {
		var out []uint32
		for _, s := range list {
			n, err := strconv.ParseUint(s, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("%q is not an id", s)
			}
			out = append(out, uint32(n))
		}
		return out, nil
	}
	switch {
	case len(args) == 4 && args[0] == "ensure":
		n, err := ids(args[2:])
		if err != nil {
			return 0, err
		}
		return 0, EnsureOwnedDir(args[1], n[0], n[1])
	case len(args) >= 4 && args[0] == "tree":
		n, err := ids(args[2:])
		if err != nil {
			return 0, err
		}
		return OwnTree(args[1], n[0], n[1], n[2:])
	case len(args) == 3 && args[0] == "rename":
		return 0, RenameDir(args[1], args[2])
	}
	return 0, errors.New("unknown request")
}

func Own(ctx context.Context, args ...string) error {
	if IsRoot() {
		skipped, err := RunOwn(args)
		PrintSkipped(skipped)
		return err
	}
	return Run(Privileged(ctx, Executable(), append([]string{OwnCommand}, args...)...))
}

func PrintSkipped(n int) {
	if n > 0 {
		fmt.Fprintf(os.Stderr, "left %d entries with their owner (links, special files or files of another user)\n", n)
	}
}

func ID(n uint32) string { return strconv.FormatUint(uint64(n), 10) }
