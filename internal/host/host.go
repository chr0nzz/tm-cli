package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	lookPath = exec.LookPath
	geteuid  = os.Geteuid
	pipeWait = 5 * time.Second
)

func IsRoot() bool { return geteuid() == 0 }

func CurrentUser() string {
	uid := strconv.Itoa(geteuid())
	if acct, err := LookupAccountID(uid); err == nil {
		return acct.Name
	}
	return uid
}

func HasCommand(name string) bool {
	_, err := lookPath(name)
	return err == nil
}

func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}

func Privileged(ctx context.Context, name string, args ...string) *exec.Cmd {
	if IsRoot() {
		return Command(ctx, name, args...)
	}
	if !HasCommand("sudo") {
		cmd := Command(ctx, name, args...)
		cmd.Err = fmt.Errorf("sudo is required for %s", filepath.Base(name))
		return cmd
	}
	return Command(ctx, "sudo", append([]string{name}, args...)...)
}

func PrivilegedQuery(ctx context.Context, name string, args ...string) *exec.Cmd {
	if IsRoot() || !HasCommand("sudo") {
		return Privileged(ctx, name, args...)
	}
	return Command(ctx, "sudo", append([]string{"-n", name}, args...)...)
}

func RunAs(ctx context.Context, user, name string, args ...string) *exec.Cmd {
	cmd := runAs(ctx, user, name, args...)
	cmd.WaitDelay = pipeWait
	return cmd
}

func runAs(ctx context.Context, user, name string, args ...string) *exec.Cmd {
	if user == "" {
		return Command(ctx, name, args...)
	}
	acct, lookupErr := LookupAccount(user)
	if lookupErr == nil && int(acct.UID) == geteuid() {
		cmd := Command(ctx, name, args...)
		ownSession(cmd, nil)
		return cmd
	}
	if IsRoot() {
		cmd := Command(ctx, name, args...)
		if lookupErr != nil {
			cmd.Err = fmt.Errorf("cannot run %s as %s: %w", filepath.Base(name), user, lookupErr)
			return cmd
		}
		switchAccount(cmd, acct)
		return cmd
	}
	if !HasCommand("sudo") {
		cmd := Command(ctx, name, args...)
		cmd.Err = fmt.Errorf("sudo is required to run %s as %s", filepath.Base(name), user)
		return cmd
	}
	target := user
	if lookupErr == nil {
		target = acct.Name
	} else if _, err := strconv.ParseUint(user, 10, 32); err == nil {
		target = "#" + user
	}
	run := append([]string{name}, args...)
	if HasCommand("setsid") {
		run = append([]string{"setsid", "-w"}, run...)
	}
	cmd := Command(ctx, "sudo", append([]string{"-u", target}, run...)...)
	cmd.Dir = "/"
	cmd.Cancel = func() error { return stopBuild(cmd.Process.Pid, target) }
	return cmd
}

func switchAccount(cmd *exec.Cmd, acct Account) {
	cmd.Env = accountEnv(acct)
	ownSession(cmd, &syscall.Credential{Uid: acct.UID, Gid: acct.GID, Groups: acct.Groups})
}

func ownSession(cmd *exec.Cmd, cred *syscall.Credential) {
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Credential: cred}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

func accountEnv(acct Account) []string {
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	env := []string{"PATH=" + path, "HOME=" + acct.Home, "USER=" + acct.Name, "LOGNAME=" + acct.Name}
	for _, k := range []string{"TERM", "LANG", "LC_ALL", "LC_CTYPE", "http_proxy", "https_proxy", "no_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func Run(cmd *exec.Cmd) error {
	if cmd.WaitDelay > 0 {
		if cmd.Stdout == nil {
			cmd.Stdout = struct{ io.Writer }{os.Stdout}
		}
		if cmd.Stderr == nil {
			cmd.Stderr = struct{ io.Writer }{os.Stderr}
		}
	} else if cmd.Stdin == nil {
		cmd.Stdin = os.Stdin
	}
	if cmd.Stdout == nil {
		cmd.Stdout = os.Stdout
	}
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return wrapErr(cmd, err, "")
	}
	return nil
}

func Output(cmd *exec.Cmd) (string, error) {
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return s, wrapErr(cmd, err, s)
	}
	return s, nil
}

func wrapErr(cmd *exec.Cmd, err error, out string) error {
	name := displayName(cmd)
	if cmd.Err != nil && errors.Is(err, cmd.Err) {
		return err
	}
	if out != "" {
		return fmt.Errorf("%s: %w: %s", name, err, out)
	}
	return fmt.Errorf("%s: %w", name, err)
}

func displayName(cmd *exec.Cmd) string {
	args := cmd.Args
	if len(args) == 0 {
		return filepath.Base(cmd.Path)
	}
	if filepath.Base(args[0]) != "sudo" {
		return filepath.Base(args[0])
	}
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") {
			return filepath.Base(a)
		}
	}
	return "sudo"
}

func Executable() string {
	p, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func SudoPreflight(ctx context.Context, reasons []string, log func(string)) error {
	if IsRoot() {
		return nil
	}
	if !HasCommand("sudo") {
		if len(reasons) > 0 {
			return fmt.Errorf("sudo is required for: %s", strings.Join(reasons, ", "))
		}
		return errors.New("sudo is required")
	}
	if log != nil {
		if len(reasons) > 0 {
			log("this install uses sudo for: " + strings.Join(reasons, ", "))
		} else {
			log("this install uses sudo for privileged steps")
		}
	}
	if Run(Command(ctx, "sudo", "-n", "true")) == nil {
		return nil
	}
	if !terminalAvailable() {
		return errors.New("sudo needs a password and there is no terminal to ask on: run tm from a terminal, or give this user passwordless sudo for an unattended install")
	}
	if err := Run(Command(ctx, "sudo", "-v")); err != nil {
		return fmt.Errorf("sudo authentication failed: %w", err)
	}
	return nil
}

func terminalAvailable() bool {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	f.Close()
	return true
}
