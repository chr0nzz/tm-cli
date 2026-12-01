package installer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/state"
)

const serviceUserSection = "tm reconfigure --section user"

var (
	fileOwner   = host.FileOwner
	isDir       = host.IsDir
	treeOwnedBy = host.TreeOwnedBy
	chownTree   = func(path, owner string) error { return host.Chown(path, owner, true) }
)

var errInstallAsRoot = errors.New("native.service_user is false, so Traefik Manager would run as root: run tm as the user it should run as, without sudo, or set native.service_user to true")

func rootBuildError(dir string) error {
	return fmt.Errorf("the service and %s belong to root, and tm does not build Traefik Manager as root: run %s and choose the dedicated system user, then run tm update again (tm update traefik and tm update crowdsec still work)", dir, serviceUserSection)
}

func nativeUnitUser() (string, bool) {
	path := unitPathFor(nativeUnit)
	if !host.Exists(path) {
		return "", false
	}
	data, err := host.ReadFile(path)
	if err != nil {
		return "", false
	}
	files := [][]byte{data}
	dropIns, _ := filepath.Glob(path + ".d/*.conf")
	for _, p := range dropIns {
		if data, err := host.ReadFile(p); err == nil {
			files = append(files, data)
		}
	}
	user := state.UnitUser(files...)
	if user == "" {
		user = "root"
	}
	return user, true
}

func installDirOwner(dir string) (host.Account, bool) {
	if !isDir(dir) {
		return host.Account{}, false
	}
	name, err := fileOwner(dir)
	if err != nil {
		return host.Account{}, false
	}
	acct, err := host.LookupAccount(name)
	return acct, err == nil
}

func (in *Installer) buildUser(a *answers.Answers) (string, error) {
	if a.Native.ServiceUser {
		if acct, err := host.LookupAccount(nativeUser); err == nil && acct.IsRoot() {
			return "", fmt.Errorf("the %s user has uid 0, and tm does not build Traefik Manager as root", nativeUser)
		}
		return nativeUser, nil
	}
	owner, found := installDirOwner(a.Native.InstallDir)
	if found && !owner.IsRoot() {
		return owner.Name, nil
	}
	if name, ok := nativeUnitUser(); ok {
		if acct, err := host.LookupAccount(name); err == nil && !acct.IsRoot() {
			return acct.Name, nil
		}
	}
	return "", rootBuildError(a.Native.InstallDir)
}

func (in *Installer) installBuilder(ctx context.Context, a *answers.Answers) (string, error) {
	if a.Native.ServiceUser {
		if err := in.ensureNativeUser(ctx); err != nil {
			return "", err
		}
		return in.buildUser(a)
	}
	if isDir(a.Native.InstallDir) {
		builder, err := in.buildUser(a)
		if err == nil || host.IsRoot() {
			return builder, err
		}
	}
	if host.IsRoot() {
		return "", errInstallAsRoot
	}
	return host.CurrentUser(), nil
}

func (in *Installer) runUser(a, prev *answers.Answers) string {
	if a.Mode != answers.ModeTMNative {
		return host.CurrentUser()
	}
	if a.Native.ServiceUser {
		return nativeUser
	}
	if prev != nil && prev.Native.ServiceUser {
		return host.CurrentUser()
	}
	if name, ok := nativeUnitUser(); ok {
		if acct, err := host.LookupAccount(name); err == nil {
			return acct.Name
		}
	}
	if owner, ok := installDirOwner(a.Native.InstallDir); ok && !owner.IsRoot() {
		return owner.Name
	}
	return host.CurrentUser()
}

func isRootUser(name string) bool {
	acct, err := host.LookupAccount(name)
	return err == nil && acct.IsRoot()
}

func checkInstallDir(dir string) error {
	if host.Exists(filepath.Join(dir, ".git")) {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s is not empty and is not a Traefik Manager checkout: choose another install directory", dir)
	}
	return nil
}

func (in *Installer) ownTree(dir, user string) error {
	acct, err := host.LookupAccount(user)
	if err != nil {
		return err
	}
	if treeOwnedBy(dir, acct.UID) {
		return nil
	}
	return chownTree(dir, acct.Name+":")
}

func buildCmd(ctx context.Context, user, dir string, args ...string) *exec.Cmd {
	return host.RunAs(ctx, user, "env", append([]string{"HOME=" + dir}, args...)...)
}

func (in *Installer) runBuild(ctx context.Context, user, dir string, args ...string) error {
	return runCmd(buildCmd(ctx, user, dir, args...))
}
