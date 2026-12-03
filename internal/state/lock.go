package state

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/chr0nzz/tm-cli/internal/host"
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

type Lock struct{ f *os.File }

func (l *Lock) Unlock() {
	if l != nil && l.f != nil {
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
)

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
	info, err := statLockDir(dir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, lockName)
	for range 5 {
		f, err := openLockFile(path, info)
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
		if samePath(f, path) {
			return &Lock{f: f}, nil
		}
		f.Close()
	}
	return nil, fmt.Errorf("lock %s: the file keeps changing", path)
}

func statLockDir(dir string) (lockDirInfo, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return lockDirInfo{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.IsDir() {
		return lockDirInfo{}, fmt.Errorf("%s is not a real directory", dir)
	}
	return lockDirInfo{owner: st.Uid, gid: st.Gid, root: st.Uid == 0 && fi.Mode().Perm()&0o022 == 0}, nil
}

func openLockFile(path string, dir lockDirInfo) (*os.File, error) {
	euid := uint32(lockEUID())
	if euid != 0 && lockPrivileged(filepath.Dir(path)) {
		if !dir.root {
			return nil, fmt.Errorf("%s belongs to another user: run tm as its owner", filepath.Dir(path))
		}
		if err := prepareLockAsUser(path, euid); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%s is a symbolic link: remove it and run tm again", path)
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, fmt.Errorf("cannot open %s: run tm as the user that owns the install, or with sudo", path)
		}
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := checkLockFile(f, path, euid, dir); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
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
	owner := st.Uid
	if !lockOwnerAllowed(owner, euid, dir.owner) {
		if euid != 0 || !dir.root {
			return fmt.Errorf("%s belongs to uid %d, not to root or the owner of the install: remove it and run tm again", path, owner)
		}
		owner = 0
		if err := f.Chown(0, 0); err != nil {
			return err
		}
	}
	if euid == 0 && owner == 0 && dir.owner != 0 {
		return f.Chown(int(dir.owner), int(dir.gid))
	}
	return nil
}

func lockOwnerAllowed(owner, euid, dirOwner uint32) bool {
	return owner == 0 || owner == euid || owner == dirOwner
}

func prepareLockAsUser(path string, euid uint32) error {
	group := host.ID(uint32(lockEGID()))
	fi, err := os.Lstat(path)
	if err == nil {
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || !fi.Mode().IsRegular() || st.Nlink != 1 {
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
		if _, err := os.Lstat(path); err != nil {
			return fmt.Errorf("create %s: %w", path, linkErr)
		}
	}
	return nil
}

func samePath(f *os.File, path string) bool {
	a, err := f.Stat()
	if err != nil {
		return false
	}
	b, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return os.SameFile(a, b)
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
