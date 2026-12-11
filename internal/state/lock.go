package state

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/chr0nzz/tm-cli/internal/host"
	"golang.org/x/sys/unix"
)

var ErrLocked = errors.New("another tm run is working on this install")

var procRoot = "/proc"

var lockCommands = map[string]bool{"install": true, "update": true, "reconfigure": true, "add": true, "uninstall": true}

type LockedError struct {
	Dir    string
	PID    int
	Holder string
}

func (e *LockedError) Error() string {
	who := "another tm run"
	if e.PID > 0 {
		who += " (pid " + strconv.Itoa(e.PID)
		if e.Holder != "" {
			who += ": " + e.Holder
		}
		who += ")"
	}
	return fmt.Sprintf("%s is working on this install, so this one stops: wait for it to finish and try again. The lock on %s is released as soon as that run exits", who, e.Dir)
}

func (e *LockedError) Unwrap() error { return ErrLocked }

type Lock struct {
	f       *os.File
	restore string
}

func (l *Lock) Unlock() {
	if l != nil && l.f != nil {
		if l.restore != "" {
			_ = lockRestoreOwner(l.restore)
		}
		l.f.Close()
		l.f = nil
	}
}

const lockName = "tm.lock"

var (
	lockEUID         = os.Geteuid
	lockEGID         = os.Getegid
	lockPrivileged   = host.NeedsPrivilege
	runLockPrivilege = func(name string, args ...string) error {
		return host.Run(host.Privileged(context.Background(), name, args...))
	}
	lockRestoreOwner = func(path string) error {
		if !host.HasCommand("sudo") {
			return nil
		}
		return host.Run(lockRestoreCmd(path))
	}
	lockChown      = func(f *os.File, uid, gid int) error { return f.Chown(uid, gid) }
	lockBeforeOpen = func(string) {}
)

func lockRestoreCmd(path string) *exec.Cmd {
	cmd := host.Command(context.Background(), "sudo", "-n", "chown", "-h", "--", "0:0", path)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd
}

type lockDirInfo struct {
	owner uint32
	gid   uint32
	root  bool
}

func LockFor(statePath string) (*Lock, error) {
	dir := filepath.Dir(filepath.Clean(statePath))
	if err := mkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	d, info, err := openLockDir(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	path := filepath.Join(dir, lockName)
	for range 5 {
		lockBeforeOpen(dir)
		f, handed, err := openLockFile(d, path, info)
		if err != nil {
			return nil, err
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			defer f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				pid, holder := lockHolder(f)
				return nil, &LockedError{Dir: dir, PID: pid, Holder: holder}
			}
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if sameEntry(d, f) {
			l := &Lock{f: f}
			if handed {
				l.restore = path
			}
			return l, nil
		}
		f.Close()
	}
	return nil, fmt.Errorf("lock %s: the file keeps changing", path)
}

func openLockDir(dir string) (*os.File, lockDirInfo, error) {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
			return nil, lockDirInfo{}, fmt.Errorf("%s is not a real directory", dir)
		}
		return nil, lockDirInfo{}, err
	}
	fi, err := d.Stat()
	if err != nil {
		d.Close()
		return nil, lockDirInfo{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.IsDir() {
		d.Close()
		return nil, lockDirInfo{}, fmt.Errorf("%s is not a real directory", dir)
	}
	return d, dirInfo(st.Uid, st.Gid, fi.Mode().Perm()), nil
}

func dirInfo(uid, gid uint32, perm os.FileMode) lockDirInfo {
	return lockDirInfo{owner: uid, gid: gid, root: uid == 0 && perm&0o022 == 0}
}

func openLockFile(d *os.File, path string, dir lockDirInfo) (*os.File, bool, error) {
	euid := uint32(lockEUID())
	handed := false
	if euid != 0 && lockPrivileged(filepath.Dir(path)) {
		if !dir.root {
			return nil, false, fmt.Errorf("%s belongs to another user: run tm as its owner", filepath.Dir(path))
		}
		if err := prepareLockAsUser(d, path, euid); err != nil {
			return nil, false, err
		}
		handed = true
	}
	fd, err := unix.Openat(int(d.Fd()), lockName, unix.O_RDONLY|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, false, fmt.Errorf("%s is a symbolic link: remove it and run tm again", path)
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, false, fmt.Errorf("cannot open %s: run tm as the user that owns the install, or with sudo", path)
		}
		return nil, false, fmt.Errorf("open %s: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	if err := checkLockFile(f, path, euid, dir); err != nil {
		f.Close()
		return nil, false, err
	}
	return f, handed, nil
}

func checkLockFile(f *os.File, path string, euid uint32, dir lockDirInfo) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.Mode().IsRegular() || st.Nlink != 1 {
		return fmt.Errorf("%s is not a plain file: remove it and run tm again", path)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s can be opened by other users: remove it and run tm again", path)
	}
	return fixLockOwner(f, path, st.Uid, euid, dir)
}

func fixLockOwner(f *os.File, path string, owner, euid uint32, dir lockDirInfo) error {
	if !lockOwnerAllowed(owner, euid, dir.owner) {
		if euid != 0 || dir.owner != 0 {
			return fmt.Errorf("%s belongs to uid %d, not to root or the owner of the install: remove it and run tm again", path, owner)
		}
		owner = 0
		if err := lockChown(f, 0, 0); err != nil {
			return err
		}
	}
	if euid == 0 && owner == 0 && dir.owner != 0 {
		return lockChown(f, int(dir.owner), int(dir.gid))
	}
	return nil
}

func lockOwnerAllowed(owner, euid, dirOwner uint32) bool {
	return owner == 0 || owner == euid || owner == dirOwner
}

func statAt(d *os.File, name string) (*unix.Stat_t, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(d.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, &os.PathError{Op: "lstat", Path: name, Err: err}
	}
	return &st, nil
}

func prepareLockAsUser(d *os.File, path string, euid uint32) error {
	group := host.ID(uint32(lockEGID()))
	st, err := statAt(d, lockName)
	if err == nil {
		if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
			return fmt.Errorf("%s is not a plain file: remove it and run tm again", path)
		}
		if st.Uid == euid {
			return nil
		}
		return runLockPrivilege("chown", "-h", "--", host.ID(euid)+":"+group, path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	tmp := path + "." + hex.EncodeToString(b[:])
	if err := runLockPrivilege("install", "-m", "0600", "-o", host.ID(euid), "-g", group, "/dev/null", tmp); err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	linkErr := runLockPrivilege("ln", "-T", "--", tmp, path)
	if err := runLockPrivilege("rm", "-f", "--", tmp); err != nil {
		return err
	}
	if linkErr != nil {
		if _, err := statAt(d, lockName); err != nil {
			return fmt.Errorf("create %s: %w", path, linkErr)
		}
	}
	return nil
}

func sameEntry(d, f *os.File) bool {
	a, err := f.Stat()
	if err != nil {
		return false
	}
	st, ok := a.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	b, err := statAt(d, lockName)
	if err != nil {
		return false
	}
	return uint64(b.Dev) == uint64(st.Dev) && b.Ino == st.Ino
}

func lockHolder(f *os.File) (int, string) {
	fi, err := f.Stat()
	if err != nil {
		return 0, ""
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, ""
	}
	locks, err := os.Open(filepath.Join(procRoot, "locks"))
	if err != nil {
		return 0, ""
	}
	defer locks.Close()
	want := fmt.Sprintf("%02x:%02x:%d", devMajor(st.Dev), devMinor(st.Dev), st.Ino)
	suffix := ":" + strconv.FormatUint(st.Ino, 10)
	exact, loose := 0, map[int]bool{}
	sc := bufio.NewScanner(locks)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 6 || fields[1] != "FLOCK" || !strings.HasSuffix(fields[5], suffix) {
			continue
		}
		pid, err := strconv.Atoi(fields[4])
		if err != nil || pid <= 0 {
			continue
		}
		if fields[5] == want {
			exact = pid
			break
		}
		loose[pid] = true
	}
	if exact == 0 && len(loose) == 1 {
		for pid := range loose {
			exact = pid
		}
	}
	if exact == 0 {
		return 0, ""
	}
	return exact, processName(exact)
}

func processName(pid int) string {
	data, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return ""
	}
	args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
	if len(args) == 0 || args[0] == "" {
		return ""
	}
	name := filepath.Base(args[0])
	for _, a := range args[1:] {
		if lockCommands[a] {
			name += " " + a
			break
		}
	}
	if len(name) > 60 {
		name = name[:60]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, name)
}

func devMajor(dev uint64) uint64 { return (dev>>8)&0xfff | (dev>>32)&^uint64(0xfff) }

func devMinor(dev uint64) uint64 { return dev&0xff | (dev>>12)&^uint64(0xff) }
