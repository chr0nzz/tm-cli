package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const writeOK = 0x2

func NeedsPrivilege(path string) bool {
	if IsRoot() {
		return false
	}
	p := filepath.Clean(path)
	for {
		if _, err := os.Lstat(p); err == nil {
			return syscall.Access(p, writeOK) != nil
		}
		parent := filepath.Dir(p)
		if parent == p {
			return true
		}
		p = parent
	}
}

func octal(mode os.FileMode) string {
	return fmt.Sprintf("%04o", mode.Perm())
}

func WriteFile(path string, data []byte, mode os.FileMode) error {
	if !NeedsPrivilege(path) {
		if err := WriteAtomic(path, data, mode); err == nil {
			return nil
		} else if !errors.Is(err, fs.ErrPermission) {
			return err
		}
	}
	tmp, err := os.CreateTemp("", "tm-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return Run(Privileged(context.Background(), "install", "-m", octal(mode), "-D", tmp.Name(), path))
}

func WriteAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tm-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func WriteFileOwned(path string, data []byte, mode os.FileMode, uid, gid uint32) error {
	if !NeedsPrivilege(path) {
		if err := writeAtomicOwned(path, data, mode, uid, gid); err == nil {
			return nil
		} else if !errors.Is(err, fs.ErrPermission) {
			return err
		}
	}
	tmp, err := os.CreateTemp("", "tm-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return Run(Privileged(context.Background(), "install", "-m", octal(mode), "-o", ID(uid), "-g", ID(gid), tmp.Name(), path))
}

func writeAtomicOwned(path string, data []byte, mode os.FileMode, uid, gid uint32) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tm-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if int(uid) != os.Geteuid() || int(gid) != os.Getegid() {
		if err := tmp.Chown(int(uid), int(gid)); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Chmod(mode.Perm()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func MkdirAll(path string, mode os.FileMode) error {
	if !NeedsPrivilege(path) {
		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.Mkdir(path, mode); err != nil {
			return err
		}
		return chmodNewDir(path, mode)
	}
	return Run(Privileged(context.Background(), "mkdir", "-p", "-m", octal(mode), path))
}

func chmodNewDir(path string, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Mode().Perm() == mode {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if _, err := f.ReadDir(1); !ok || int(st.Uid) != geteuid() || !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s changed while it was created", path)
	}
	return f.Chmod(mode)
}

func ReadFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil || !errors.Is(err, fs.ErrPermission) || IsRoot() {
		return data, err
	}
	cmd := Privileged(context.Background(), "cat", path)
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("read %s: %s", path, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return out, nil
}

func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func IsDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func Remove(path string, recursive bool) error {
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if !errors.Is(err, fs.ErrPermission) {
			return err
		}
	} else {
		var err error
		if recursive {
			err = os.RemoveAll(path)
		} else {
			err = os.Remove(path)
		}
		if err == nil || !errors.Is(err, fs.ErrPermission) || IsRoot() {
			return err
		}
	}
	args := []string{"-f"}
	if recursive {
		args = []string{"-rf"}
	}
	args = append(args, path)
	return Run(Privileged(context.Background(), "rm", args...))
}

func FileOwner(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "", fmt.Errorf("cannot read the owner of %s", path)
	}
	uid := strconv.FormatUint(uint64(st.Uid), 10)
	if u, err := user.LookupId(uid); err == nil {
		return u.Username, nil
	}
	return uid, nil
}
