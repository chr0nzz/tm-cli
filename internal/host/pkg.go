package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

func RunRemoteScript(ctx context.Context, url string) error {
	script, err := fetch(ctx, url)
	if err != nil {
		return err
	}
	sh := Privileged(ctx, "sh")
	sh.Stdin = bytes.NewReader(script)
	return Run(sh)
}

var packageManagers = []string{"apt-get", "dnf", "yum", "zypper", "pacman"}

func PackageManager() (string, error) {
	for _, pm := range packageManagers {
		if HasCommand(pm) {
			return pm, nil
		}
	}
	return "", fmt.Errorf("no supported package manager found (looked for %s)", strings.Join(packageManagers, ", "))
}

func InstallPackageArgs(pm, pkg string) []string {
	switch pm {
	case "apt-get":
		return []string{"apt-get", "install", "-y", pkg}
	case "dnf", "yum":
		return []string{pm, "install", "-y", pkg}
	case "zypper":
		return []string{"zypper", "--non-interactive", "install", pkg}
	case "pacman":
		return []string{"pacman", "-S", "--needed", "--noconfirm", pkg}
	}
	return nil
}

func InstallPackage(ctx context.Context, pkg string) error {
	pm, err := PackageManager()
	if err != nil {
		return err
	}
	args := InstallPackageArgs(pm, pkg)
	if len(args) == 0 {
		return fmt.Errorf("no install command for package manager %s", pm)
	}
	if pm == "apt-get" {
		if err := Run(Privileged(ctx, "apt-get", "update", "-qq")); err != nil {
			return err
		}
	}
	return Run(Privileged(ctx, args[0], args[1:]...))
}

var ErrPartialUpgrade = errors.New("pacman does not support upgrading one package on its own")

func UpgradePackageArgs(pm, pkg string) ([]string, error) {
	switch pm {
	case "apt-get":
		return []string{"apt-get", "install", "-y", "--only-upgrade", pkg}, nil
	case "dnf", "yum":
		return []string{pm, "upgrade", "-y", pkg}, nil
	case "zypper":
		return []string{"zypper", "--non-interactive", "update", pkg}, nil
	case "pacman":
		return nil, ErrPartialUpgrade
	}
	return nil, fmt.Errorf("no upgrade command for package manager %s", pm)
}

func CandidateVersionArgs(pm, pkg string) []string {
	switch pm {
	case "apt-get":
		return []string{"apt-cache", "policy", pkg}
	case "dnf", "yum":
		return []string{pm, "-q", "check-update", pkg}
	}
	return nil
}

func ParseCandidateVersion(pm, pkg, out string) (installed, candidate string) {
	switch pm {
	case "apt-get":
		for _, line := range strings.Split(out, "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
			if !ok {
				continue
			}
			v = strings.TrimSpace(v)
			if v == "(none)" {
				v = ""
			}
			switch k {
			case "Installed":
				if installed == "" {
					installed = v
				}
			case "Candidate":
				if candidate == "" {
					candidate = v
				}
			}
		}
	case "dnf", "yum":
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 && (f[0] == pkg || strings.HasPrefix(f[0], pkg+".")) {
				candidate = f[1]
			}
		}
	}
	return installed, candidate
}

func CompareDebVersions(a, b string) int {
	ae, au, ar := splitDebVersion(a)
	be, bu, br := splitDebVersion(b)
	if ae != be {
		if ae < be {
			return -1
		}
		return 1
	}
	if c := debCompare(au, bu); c != 0 {
		return c
	}
	return debCompare(ar, br)
}

func splitDebVersion(v string) (int, string, string) {
	v = strings.TrimSpace(v)
	epoch := 0
	if i := strings.Index(v, ":"); i > 0 {
		if n, err := strconv.Atoi(v[:i]); err == nil {
			epoch = n
			v = v[i+1:]
		}
	}
	rev := ""
	if i := strings.LastIndex(v, "-"); i >= 0 {
		v, rev = v[:i], v[i+1:]
	}
	return epoch, v, rev
}

func debOrder(s string, i int) int {
	if i >= len(s) {
		return 0
	}
	c := s[i]
	switch {
	case c >= '0' && c <= '9':
		return 0
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		return int(c)
	case c == '~':
		return -1
	}
	return int(c) + 256
}

func isDigit(s string, i int) bool { return i < len(s) && s[i] >= '0' && s[i] <= '9' }

func debCompare(a, b string) int {
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		for i < len(a) && !isDigit(a, i) || j < len(b) && !isDigit(b, j) {
			ac, bc := debOrder(a, i), debOrder(b, j)
			if ac != bc {
				if ac < bc {
					return -1
				}
				return 1
			}
			i++
			j++
		}
		for i < len(a) && a[i] == '0' {
			i++
		}
		for j < len(b) && b[j] == '0' {
			j++
		}
		first := 0
		for isDigit(a, i) && isDigit(b, j) {
			if first == 0 {
				first = int(a[i]) - int(b[j])
			}
			i++
			j++
		}
		if isDigit(a, i) {
			return 1
		}
		if isDigit(b, j) {
			return -1
		}
		if first != 0 {
			if first < 0 {
				return -1
			}
			return 1
		}
	}
	return 0
}
