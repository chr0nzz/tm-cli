package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
)

const serviceUserSection = "tm reconfigure --section user"

var (
	ownerOf          = lstatOwner
	ownPath          = host.Own
	trustedPath      = host.CheckTrustedPath
	unitUser         = systemdUnitUser
	userExists       = host.UserExists
	addSystemUser    = host.AddSystemUser
	addUserToGroup   = host.AddUserToGroup
	errInstallAsRoot = errors.New("native.service_user is false, so Traefik Manager would run as root: run tm as the user it should run as, without sudo, or set native.service_user to true")
)

func lstatOwner(path string) (uint32, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("cannot read the owner of %s", path)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return 0, fmt.Errorf("%s is a symbolic link", path)
	}
	return st.Uid, nil
}

func systemdUnitUser(ctx context.Context) (string, bool, error) {
	out, err := outputCmd(host.Command(ctx, "systemctl", "show", "-p", "LoadState", "-p", "User", nativeUnit+".service"))
	if err != nil {
		return "", false, fmt.Errorf("read the user of %s.service: %w", nativeUnit, err)
	}
	user, loaded := "", false
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "LoadState":
			loaded = v == "loaded"
		case "User":
			user = v
		}
	}
	if user == "" {
		user = "root"
	}
	return user, loaded, nil
}

func ownershipError(dir, detail string) error {
	return fmt.Errorf("%s, and tm only builds Traefik Manager as the one regular user that owns %s and runs the service: run %s and choose the dedicated system user, then run tm update again (tm update traefik and tm update crowdsec still work)", detail, dir, serviceUserSection)
}

func installOwner(dir string) (uint32, error) {
	uid, err := ownerOf(dir)
	if err != nil {
		return 0, err
	}
	for _, name := range []string{".git", "venv"} {
		p := filepath.Join(dir, name)
		sub, err := ownerOf(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if sub != uid {
			return 0, fmt.Errorf("%s and %s have different owners", dir, p)
		}
	}
	return uid, nil
}

func (in *Installer) buildUser(ctx context.Context, a *answers.Answers) (string, error) {
	dir := a.Native.InstallDir
	uid, err := installOwner(dir)
	if err != nil {
		return "", ownershipError(dir, err.Error())
	}
	if uid == 0 {
		return "", ownershipError(dir, dir+" belongs to root")
	}
	if a.Native.ServiceUser {
		acct, err := host.LookupAccount(nativeUser)
		if err != nil {
			return "", err
		}
		if acct.UID != uid {
			return "", ownershipError(dir, fmt.Sprintf("%s does not belong to %s", dir, nativeUser))
		}
	}
	name, found, err := unitUser(ctx)
	if err != nil {
		return "", err
	}
	if !found {
		acct, err := host.LookupAccountID(host.ID(uid))
		if err != nil {
			return "", ownershipError(dir, err.Error())
		}
		return acct.Name, nil
	}
	acct, err := host.LookupAccount(name)
	if err != nil {
		return "", ownershipError(dir, err.Error())
	}
	if acct.UID != uid {
		return "", ownershipError(dir, fmt.Sprintf("the service runs as %s but %s belongs to uid %d", acct.Name, dir, uid))
	}
	return acct.Name, nil
}

func (in *Installer) installBuilder(ctx context.Context, a *answers.Answers) (string, error) {
	if a.Native.ServiceUser {
		if err := in.ensureNativeUser(ctx); err != nil {
			return "", err
		}
		acct, err := host.LookupAccount(nativeUser)
		if err != nil {
			return "", err
		}
		if acct.IsRoot() {
			return "", fmt.Errorf("the %s user has uid 0, and tm does not build Traefik Manager as root", nativeUser)
		}
		return nativeUser, nil
	}
	if host.IsRoot() {
		return "", errInstallAsRoot
	}
	return host.CurrentUser(), nil
}

func (in *Installer) runUser(ctx context.Context, a, prev *answers.Answers) (string, error) {
	if a.Mode != answers.ModeTMNative {
		return host.CurrentUser(), nil
	}
	if a.Native.ServiceUser {
		return nativeUser, nil
	}
	if prev == nil || prev.Native.ServiceUser {
		return host.CurrentUser(), nil
	}
	name, found, err := unitUser(ctx)
	if err != nil || found {
		return name, err
	}
	return host.CurrentUser(), nil
}

func isRootUser(name string) bool {
	acct, err := host.LookupAccount(name)
	return err == nil && acct.IsRoot()
}

func ensureOwned(ctx context.Context, dir, user string) error {
	acct, err := host.LookupAccount(user)
	if err != nil {
		return err
	}
	if uid, err := ownerOf(dir); err == nil && uid == acct.UID && host.IsDir(dir) {
		return nil
	}
	if !host.IsRoot() && host.CurrentUser() == acct.Name && !host.NeedsPrivilege(dir) {
		return os.MkdirAll(dir, 0o755)
	}
	return ownPath(ctx, "ensure", filepath.Clean(dir), host.ID(acct.UID), host.ID(acct.GID))
}

func ownTree(ctx context.Context, path, user string, from ...uint32) error {
	acct, err := host.LookupAccount(user)
	if err != nil {
		return err
	}
	args := []string{"tree", filepath.Clean(path), host.ID(acct.UID), host.ID(acct.GID)}
	for _, uid := range from {
		args = append(args, host.ID(uid))
	}
	return ownPath(ctx, args...)
}

func checkInstallDir(dir string) (bool, error) {
	git := filepath.Join(dir, ".git")
	if _, err := os.Lstat(git); err == nil {
		origin, err := checkoutOrigin(git)
		if err != nil {
			return false, fmt.Errorf("%s is not a Traefik Manager checkout: %w", dir, err)
		}
		if strings.TrimSuffix(strings.TrimSuffix(origin, "/"), ".git") != strings.TrimSuffix(nativeRepo, ".git") {
			return false, fmt.Errorf("%s is not a Traefik Manager checkout: choose another install directory", dir)
		}
		return true, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	if len(entries) > 0 {
		return false, fmt.Errorf("%s is not empty and is not a Traefik Manager checkout: choose another install directory", dir)
	}
	return false, nil
}

func checkoutOrigin(git string) (string, error) {
	fi, err := os.Lstat(git)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", errors.New(".git is not a directory")
	}
	f, err := os.OpenFile(filepath.Join(git, "config"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New(".git/config is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return "", err
	}
	section, origin := "", ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = line
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if ok && section == `[remote "origin"]` && strings.EqualFold(strings.TrimSpace(k), "url") {
			if origin != "" {
				return "", errors.New("more than one origin url")
			}
			origin = strings.TrimSpace(v)
		}
	}
	return origin, nil
}

func buildCmd(ctx context.Context, user, dir string, args ...string) *exec.Cmd {
	cmd := host.RunAs(ctx, user, "env", append([]string{"HOME=" + dir}, args...)...)
	cmd.Dir = "/"
	cmd.Stdin = bytes.NewReader(nil)
	return cmd
}

func (in *Installer) runBuild(ctx context.Context, user, dir string, args ...string) error {
	return runCmd(buildCmd(ctx, user, dir, args...))
}

func (in *Installer) prepareData(ctx context.Context, a *answers.Answers, user string) error {
	if err := ensureOwned(ctx, a.Native.DataDir, user); err != nil {
		return err
	}
	if err := in.runBuild(ctx, user, "/", "mkdir", "-p", filepath.Join(a.Native.DataDir, "backups")); err != nil {
		return err
	}
	in.UI.OK("Data directories created at " + a.Native.DataDir)
	return nil
}

func (in *Installer) prepareSignalDir(ctx context.Context, a *answers.Answers, user string) {
	dir := filepath.Dir(a.Restart.SignalFile)
	if within(a.Native.DataDir, dir) {
		if err := in.runBuild(ctx, user, "/", "mkdir", "-p", dir); err != nil {
			in.UI.Warn("signal directory: " + err.Error())
		}
		return
	}
	if err := ensureOwned(ctx, dir, user); err != nil {
		in.UI.Warn("signal directory: " + err.Error())
		in.UI.Info("make sure " + user + " can write to " + dir)
	}
}

func usesSignalDir(a *answers.Answers) bool {
	switch a.Mode {
	case answers.ModeFullNative:
		return a.UsesRestart()
	case answers.ModeTMNative:
		return a.Mounts.StaticConfig && a.Restart.Method == answers.RestartPoisonPill
	}
	return false
}

func (in *Installer) checkSignalDir(a *answers.Answers, user string) {
	dir := filepath.Dir(a.Restart.SignalFile)
	acct, err := host.LookupAccount(user)
	if err != nil {
		return
	}
	if uid, err := ownerOf(dir); err == nil && uid != acct.UID {
		in.UI.Warn(dir + " does not belong to " + user + ", so Traefik Manager may not be able to restart Traefik")
	}
}

func within(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

var dataNames = map[string]bool{
	"manager.yml": true, "notifications.yml": true, "agents.yml": true, "templates.yml": true, "dashboard.yml": true,
	"cache": true, "geoip": true, "backups": true, "signals": true, "monitor.json": true, "notification_queue.json": true,
	"crowdsec-decisions.json": true, "crowdsec-alerts.json": true,
	".otp_key": true, ".secret_key": true, ".locks": true, ".monitor.lock": true, ".geoip.lock": true, ".rate_limits.json": true,
}

func ownData(name string) bool {
	if dataNames[name] {
		return true
	}
	for n := range dataNames {
		if strings.HasPrefix(name, n+".") {
			return true
		}
	}
	return false
}

type handover struct {
	user  string
	from  []uint32
	aside string
}

func (in *Installer) needsHandover(ctx context.Context, a, prev *answers.Answers) bool {
	if a.Mode != answers.ModeTMNative {
		return false
	}
	if a.Native.ServiceUser != prev.Native.ServiceUser {
		return true
	}
	if !a.Native.ServiceUser {
		return false
	}
	_, err := in.buildUser(ctx, a)
	return err != nil
}

func (in *Installer) planHandover(ctx context.Context, a *answers.Answers, user string) (*handover, error) {
	acct, err := host.LookupAccount(user)
	if err != nil {
		return nil, err
	}
	if acct.IsRoot() {
		return nil, errInstallAsRoot
	}
	h := &handover{user: acct.Name, from: []uint32{0}}
	for _, dir := range []string{a.Native.InstallDir, a.Native.DataDir} {
		if err := trustedPath(filepath.Clean(dir)); err != nil {
			return nil, fmt.Errorf("cannot hand the install over to %s: %w", acct.Name, err)
		}
	}
	if within(a.Native.InstallDir, a.Native.DataDir) {
		return nil, fmt.Errorf("cannot hand the install over to %s: the data directory is inside %s, move it out first", acct.Name, a.Native.InstallDir)
	}
	if name, found, err := unitUser(ctx); err != nil {
		return nil, err
	} else if found {
		if prev, err := host.LookupAccount(name); err == nil && prev.UID != 0 {
			h.from = append(h.from, prev.UID)
		}
	}
	if uid, err := ownerOf(a.Native.DataDir); errors.Is(err, os.ErrNotExist) {
		return h, nil
	} else if err != nil {
		return nil, err
	} else if uid != acct.UID && !containsID(h.from, uid) {
		return nil, fmt.Errorf("%s belongs to uid %d, which does not run the service", a.Native.DataDir, uid)
	}
	entries, err := os.ReadDir(a.Native.DataDir)
	if err != nil {
		return nil, err
	}
	var other []string
	for _, e := range entries {
		if !ownData(e.Name()) {
			other = append(other, e.Name())
		}
	}
	if len(other) == 0 {
		return h, nil
	}
	return nil, fmt.Errorf("%s also holds %s, so tm does not change its owner: move those files away, then run this again", a.Native.DataDir, strings.Join(other, ", "))
}

func containsID(list []uint32, id uint32) bool {
	for _, v := range list {
		if v == id {
			return true
		}
	}
	return false
}

func (in *Installer) rebuildAs(ctx context.Context, a *answers.Answers, h *handover) error {
	dir := filepath.Clean(a.Native.InstallDir)
	if _, err := os.Lstat(dir); err == nil {
		name := filepath.Base(dir) + ".old-" + time.Now().Format("20060102-150405")
		if err := ownPath(ctx, "rename", dir, name); err != nil {
			return err
		}
		h.aside = filepath.Join(filepath.Dir(dir), name)
	}
	if err := in.cloneOrPullNative(ctx, a, h.user); err != nil {
		return err
	}
	return in.buildNativeVenv(ctx, dir, h.user)
}

func (in *Installer) undoRebuild(ctx context.Context, a *answers.Answers, h *handover) {
	if h.aside == "" {
		return
	}
	dir := filepath.Clean(a.Native.InstallDir)
	if _, err := os.Lstat(dir); err == nil {
		failed := filepath.Base(dir) + ".failed-" + time.Now().Format("20060102-150405")
		if err := ownPath(ctx, "rename", dir, failed); err != nil {
			in.UI.Warn("could not move " + dir + " away, the previous install is in " + h.aside + ": " + err.Error())
			return
		}
		in.UI.Info("the unfinished install is in " + filepath.Join(filepath.Dir(dir), failed))
	}
	if err := ownPath(ctx, "rename", h.aside, filepath.Base(dir)); err != nil {
		in.UI.Warn("could not put the previous install back from " + h.aside + ": " + err.Error())
		return
	}
	in.UI.OK("previous install put back")
}

func (in *Installer) handOverData(ctx context.Context, a *answers.Answers, h *handover) error {
	if _, err := os.Lstat(a.Native.DataDir); errors.Is(err, os.ErrNotExist) {
		return in.prepareData(ctx, a, h.user)
	}
	return ownTree(ctx, a.Native.DataDir, h.user, h.from...)
}

func (in *Installer) finishHandover(ctx context.Context, a *answers.Answers, h *handover) error {
	if err := in.checkUnitUser(ctx, h.user); err != nil {
		return err
	}
	in.UI.Step("Moving the install to " + h.user)
	if err := in.rebuildAs(ctx, a, h); err != nil {
		return err
	}
	if err := systemctl(ctx, "stop", nativeUnit); err != nil {
		return err
	}
	if err := in.handOverData(ctx, a, h); err != nil {
		return err
	}
	in.UI.OK("install and data directories now belong to " + h.user)
	in.UI.Info("make sure " + h.user + " can read and write the Traefik files this install uses")
	if a.Native.ServiceUser && a.Mounts.StaticConfig && a.Restart.Method == answers.RestartSocket {
		if err := addUserToGroup(ctx, nativeUser, "docker"); err != nil {
			in.UI.Warn("could not add " + nativeUser + " to the docker group: " + err.Error())
		}
	}
	return nil
}

func (in *Installer) checkUnitUser(ctx context.Context, want string) error {
	acct, err := host.LookupAccount(want)
	if err != nil {
		return err
	}
	name, found, err := unitUser(ctx)
	if err != nil {
		return err
	}
	got, err := host.LookupAccount(name)
	if !found || err != nil || got.UID != acct.UID {
		return fmt.Errorf("%s.service runs as %s instead of %s: remove User= from its drop-in files (systemctl cat %s) and run this again", nativeUnit, name, want, nativeUnit)
	}
	return nil
}
