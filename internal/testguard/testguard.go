package testguard

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

var commands = []string{
	"apt-get", "cat", "chmod", "chown", "cscli", "dd", "dnf", "dnf5", "docker", "docker-compose", "doas", "git", "groupadd", "install", "journalctl",
	"mkdir", "mv", "pacman", "pip", "pkexec", "python3", "rm", "runuser", "setfacl", "setpriv", "su", "sudo", "systemctl", "useradd", "userdel", "usermod", "yum", "zypper",
}

func Run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "tm-guard-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	log := filepath.Join(dir, "ran.log")
	script := "#!/bin/sh\necho \"${0##*/} $*\" >> '" + log + "'\nexit 97\n"
	for _, name := range commands {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	code := m.Run()
	if ran, err := os.ReadFile(log); err == nil && len(ran) > 0 {
		fmt.Fprintf(os.Stderr, "tests ran system commands:\n%s", ran)
		return 1
	}
	return code
}
