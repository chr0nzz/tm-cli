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
	"regexp"
	"strings"
	"syscall"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
)

const serviceUserDocs = "https://github.com/chr0nzz/tm-cli#changing-the-service-user"

var (
	ownerOf          = lstatOwner
	createOwned      = host.CreateOwnedDir
	checkNewDir      = host.CheckNewDir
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

func manualSteps(a *answers.Answers, user string) string {
	if rootWanted(user) || !plainUser.MatchString(user) {
		return "the steps are in " + serviceUserDocs
	}
	dirs := append([]string{a.Native.InstallDir}, serviceDirs(a)...)
	for i, dir := range dirs {
		dirs[i] = shellPath(dir)
	}
	names := []string{nativeUnit}
	if a.Mode == answers.ModeFullNative {
		names = []string{traefikUnit, nativeUnit}
	}
	units := strings.Join(names, " ")
	var files, last []string
	for _, name := range names {
		files = append(files, unitPathFor(name))
		last = append(last, "systemctl show -p User "+name+" | grep -qFx 'User="+user+"'")
	}
	last = append(last, "! systemctl is-active --quiet "+units, "sudo chown -hR "+user+":$(id -g "+user+") "+strings.Join(dirs, " "), "sudo systemctl start "+units)
	steps := []string{"sudo systemctl stop " + units}
	if user == nativeUser && !userExists(nativeUser) {
		steps = append(steps, "sudo useradd --system --no-create-home --shell /usr/sbin/nologin "+nativeUser)
	}
	steps = append(steps,
		"sudo sed -i -e '/^[[:space:]]*User[[:space:]]*=/d' -e 's/^\\[Service\\]/&\\nUser="+user+"/' "+strings.Join(files, " "),
		"sudo systemctl daemon-reload",
		strings.Join(last, " && "),
	)
	return "to use one user for both, check that these directories hold nothing else, then run:\n    " + strings.Join(steps, "\n    ") + "\n  the last command changes nothing unless " + units + " stopped and uses " + user + ". If it does nothing, remove User= from the drop-in files in systemctl cat " + units + " and run the last two again\n  see " + serviceUserDocs
}

var plainUser = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]*$`)

var plainPath = regexp.MustCompile(`^[A-Za-z0-9_./+@-]+$`)

func shellPath(p string) string {
	if plainPath.MatchString(p) {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

func sameUser(x, y string) bool {
	ax, errX := host.LookupAccount(x)
	ay, errY := host.LookupAccount(y)
	return errX == nil && errY == nil && ax.UID == ay.UID
}

func ownershipError(a *answers.Answers, owner uint32, detail string) error {
	user := nativeUser
	if acct, err := host.LookupAccountID(host.ID(owner)); err == nil && owner != 0 && a.Mode == answers.ModeTMNative && !a.Native.ServiceUser {
		user = acct.Name
	}
	return fmt.Errorf("%s, and tm only builds Traefik Manager as the regular user that owns %s and runs the service\n  %s", detail, a.Native.InstallDir, manualSteps(a, user))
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
		return "", ownershipError(a, uid, err.Error())
	}
	if uid == 0 {
		return "", ownershipError(a, uid, dir+" belongs to root")
	}
	if a.Native.ServiceUser {
		acct, err := host.LookupAccount(nativeUser)
		if err != nil {
			return "", err
		}
		if acct.UID != uid {
			return "", ownershipError(a, uid, fmt.Sprintf("%s does not belong to %s", dir, nativeUser))
		}
	}
	name, found, err := unitUser(ctx)
	if err != nil {
		return "", err
	}
	if !found {
		acct, err := host.LookupAccountID(host.ID(uid))
		if err != nil {
			return "", ownershipError(a, uid, err.Error())
		}
		return acct.Name, nil
	}
	acct, err := host.LookupAccount(name)
	if err != nil {
		return "", ownershipError(a, uid, err.Error())
	}
	if acct.UID != uid {
		return "", ownershipError(a, uid, fmt.Sprintf("the service runs as %s but %s belongs to uid %d", acct.Name, dir, uid))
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
	if a.Mode == answers.ModeFullNative {
		return nativeUser, nil
	}
	if a.Mode != answers.ModeTMNative {
		return host.CurrentUser(), nil
	}
	want := host.CurrentUser()
	if a.Native.ServiceUser {
		want = nativeUser
	}
	if prev == nil {
		return want, nil
	}
	name, found, err := unitUser(ctx)
	if err != nil {
		return "", err
	}
	if !found {
		if rootWanted(want) || checkOwned(a.Native.InstallDir, want) != nil {
			return "", fmt.Errorf("%s.service is missing or not loaded, and tm only writes it again for the user that owns %s: restore the unit file and run systemctl daemon-reload, or run tm as that user", nativeUnit, a.Native.InstallDir)
		}
		return want, nil
	}
	if a.Native.ServiceUser != prev.Native.ServiceUser {
		if rootWanted(want) {
			return "", errInstallAsRoot
		}
		if !sameUser(name, want) {
			return "", fmt.Errorf("native.service_user cannot be changed while the service runs as another user\n  %s", manualSteps(a, want))
		}
		return want, nil
	}
	if a.Native.ServiceUser && !sameUser(name, nativeUser) {
		return "", fmt.Errorf("%s.service runs as %s instead of %s\n  %s", nativeUnit, name, nativeUser, manualSteps(a, nativeUser))
	}
	return name, nil
}

func rootWanted(name string) bool {
	return name == "root" || name == "0" || isRootUser(name)
}

func isRootUser(name string) bool {
	acct, err := host.LookupAccount(name)
	return err == nil && acct.IsRoot()
}

func checkOwned(dir, user string) error {
	dir = filepath.Clean(dir)
	uid, err := ownerOf(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if acct, err := host.LookupAccount(user); err != nil || acct.UID != uid {
		return fmt.Errorf("%s already exists and does not belong to %s: choose another directory or move it away, tm only uses a directory it created or one that already belongs to %s", dir, user, user)
	}
	return nil
}

func checkInstallPaths(a *answers.Answers, user string) error {
	for _, dir := range append([]string{a.Native.InstallDir}, serviceDirs(a)...) {
		dir = filepath.Clean(dir)
		if err := checkOwned(dir, user); err != nil {
			return err
		}
		if host.IsDir(dir) || !host.IsRoot() && host.CurrentUser() == user && !host.NeedsPrivilege(dir) {
			continue
		}
		if err := checkNewDir(dir); err != nil {
			return err
		}
	}
	return nil
}

func ensureOwned(ctx context.Context, dir, user string) error {
	dir = filepath.Clean(dir)
	if err := checkOwned(dir, user); err != nil {
		return err
	}
	if host.IsDir(dir) {
		return nil
	}
	acct, err := host.LookupAccount(user)
	if err != nil {
		return err
	}
	if !host.IsRoot() && host.CurrentUser() == acct.Name && !host.NeedsPrivilege(dir) {
		return os.MkdirAll(dir, 0o755)
	}
	return createOwned(ctx, dir, acct)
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

func serviceDirs(a *answers.Answers) []string {
	switch a.Mode {
	case answers.ModeFullNative:
		return []string{answers.NativeTraefikConfigDir, answers.NativeTraefikStateDir, answers.NativeTraefikLogDir, a.Native.DataDir}
	case answers.ModeTMNative:
		return []string{a.Native.DataDir}
	case answers.ModeTMDocker:
		if a.NativeTraefik() {
			return nativeTraefikDirs(a)
		}
	}
	return nil
}

func (in *Installer) serviceOwned(a *answers.Answers, path string) bool {
	if in.serviceUser == "" {
		return false
	}
	for _, dir := range serviceDirs(a) {
		if within(dir, path) {
			return true
		}
	}
	return false
}

func (in *Installer) useServiceUser(user string) {
	in.serviceUser = ""
	if !isRootUser(user) {
		in.serviceUser = user
	}
}

func (in *Installer) mkdirAsService(path string) error {
	return in.runBuild(context.Background(), in.serviceUser, "/", "mkdir", "-p", "--", path)
}

const writeScript = `umask 077; t=$(mktemp "$1.XXXXXX") || exit 1; cat > "$t" && chmod "$2" "$t" && mv -fT "$t" "$1" || { rm -f "$t"; exit 1; }`

func (in *Installer) writeAsService(path, content string, mode os.FileMode) error {
	cmd := buildCmd(context.Background(), in.serviceUser, "/", "sh", "-c", writeScript, "sh", path, fmt.Sprintf("%04o", mode.Perm()))
	cmd.Stdin = strings.NewReader(content)
	return runCmd(cmd)
}

func (in *Installer) prepareSignalDir(ctx context.Context, a *answers.Answers, user string) {
	if a.Mode != answers.ModeTMNative || !a.Mounts.StaticConfig || a.Restart.Method != answers.RestartPoisonPill {
		return
	}
	dir := filepath.Dir(a.Restart.SignalFile)
	if within(a.Native.DataDir, dir) {
		return
	}
	if err := ensureOwned(ctx, dir, user); err != nil {
		in.UI.Warn("signal directory: " + err.Error())
		in.UI.Info("make sure " + user + " can write to " + dir)
	}
}

func within(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
