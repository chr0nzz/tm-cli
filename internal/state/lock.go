package state

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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

func lockDir(path string) string {
	dir := filepath.Dir(filepath.Clean(path))
	for {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

func LockFor(statePath string) (*Lock, error) {
	dir := lockDir(statePath)
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", dir, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		defer f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			pid, holder := lockHolder(f)
			return nil, &LockedError{Dir: dir, PID: pid, Holder: holder}
		}
		return nil, fmt.Errorf("lock %s: %w", dir, err)
	}
	return &Lock{f: f}, nil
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
