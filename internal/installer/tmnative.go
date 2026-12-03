package installer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
)

type pathInfo struct {
	UID     uint32
	GID     uint32
	Perm    fs.FileMode
	Dir     bool
	Link    bool
	Regular bool
}

var (
	statPath  = hostStat
	chownPath = func(ctx context.Context, path string, acct host.Account) error {
		return runCmd(host.Privileged(ctx, "chown", "-h", "--", host.ID(acct.UID)+":"+host.ID(acct.GID), path))
	}
	lookupNativeUser = func() (host.Account, error) { return host.LookupAccount(nativeUser) }
	primaryIP        = host.PrimaryIP
)

const dryRunContainerUser = "traefik-manager-uid:traefik-manager-gid"

func hostStat(path string) (pathInfo, error) {
	fi, err := os.Lstat(path)
	if err == nil {
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return pathInfo{}, fmt.Errorf("cannot read the owner of %s", path)
		}
		return pathInfo{UID: st.Uid, GID: st.Gid, Perm: fi.Mode().Perm(), Dir: fi.IsDir(), Link: fi.Mode()&os.ModeSymlink != 0, Regular: fi.Mode().IsRegular()}, nil
	}
	if !errors.Is(err, fs.ErrPermission) || host.IsRoot() {
		return pathInfo{}, err
	}
	out, perr := outputCmd(host.Privileged(context.Background(), "stat", "-c", "%u %g %a %F", "--", path))
	if perr != nil {
		if strings.Contains(perr.Error(), "No such file") {
			return pathInfo{}, fs.ErrNotExist
		}
		return pathInfo{}, err
	}
	return parseStat(out)
}

func parseStat(out string) (pathInfo, error) {
	f := strings.SplitN(strings.TrimSpace(out), " ", 4)
	if len(f) != 4 {
		return pathInfo{}, fmt.Errorf("unexpected stat output %q", out)
	}
	uid, err1 := strconv.ParseUint(f[0], 10, 32)
	gid, err2 := strconv.ParseUint(f[1], 10, 32)
	perm, err3 := strconv.ParseUint(f[2], 8, 32)
	if err1 != nil || err2 != nil || err3 != nil {
		return pathInfo{}, fmt.Errorf("unexpected stat output %q", out)
	}
	return pathInfo{UID: uint32(uid), GID: uint32(gid), Perm: fs.FileMode(perm) & fs.ModePerm, Dir: f[3] == "directory", Link: f[3] == "symbolic link", Regular: f[3] == "regular file" || f[3] == "regular empty file"}, nil
}

func allows(info pathInfo, uid, gid uint32, bits fs.FileMode) bool {
	switch {
	case info.UID == uid:
		return info.Perm&(bits<<6) == bits<<6
	case info.GID == gid:
		return info.Perm&(bits<<3) == bits<<3
	}
	return info.Perm&bits == bits
}

func writableByOthers(info pathInfo) bool {
	return info.Dir && !info.Link && info.Perm&0o002 != 0
}

func writableDir(info pathInfo, uid, gid uint32) bool {
	return info.Dir && !info.Link && !writableByOthers(info) && allows(info, uid, gid, 0o3)
}

func containerIDs(user string) (uint32, uint32, bool) {
	u, g, ok := strings.Cut(user, ":")
	uid, err1 := strconv.ParseUint(u, 10, 32)
	gid, err2 := strconv.ParseUint(g, 10, 32)
	return uint32(uid), uint32(gid), ok && err1 == nil && err2 == nil
}

func nativeDynamicDir(a *answers.Answers) string {
	if a.Config.Layout == answers.LayoutSingle {
		return filepath.Dir(a.Config.Path)
	}
	return a.Config.Dir
}

func nativeTraefikDirs(a *answers.Answers) []string {
	dirs := []string{nativeDynamicDir(a)}
	if a.UsesRestart() {
		dirs = append(dirs, render.SignalDir(a))
	}
	return dirs
}

func (in *Installer) nativeTraefikInput(ctx context.Context, a *answers.Answers, dryRun bool) (string, render.Routing, error) {
	routing := readRouting(a)
	acct, err := lookupNativeUser()
	if err != nil {
		if dryRun {
			if err := in.checkNativeFiles(a, true); err != nil {
				return "", routing, err
			}
			in.UI.Warn("the " + nativeUser + " user does not exist here yet: the install creates it, the dry run shows " + dryRunContainerUser)
			return dryRunContainerUser, routing, nil
		}
		if err := in.ensureNativeUser(ctx); err != nil {
			return "", routing, err
		}
		if acct, err = lookupNativeUser(); err != nil {
			return "", routing, err
		}
	}
	if dryRun {
		if err := in.checkNativeFiles(a, true); err != nil {
			return "", routing, err
		}
	}
	if acct.IsRoot() {
		return "", routing, fmt.Errorf("the %s user has uid 0, and tm does not run Traefik Manager as root", nativeUser)
	}
	return host.ID(acct.UID) + ":" + host.ID(acct.GID), routing, nil
}

func readRouting(a *answers.Answers) render.Routing {
	path := answers.DefaultStaticConfigPath
	if a.Mounts.StaticConfig {
		path = a.Mounts.StaticConfigPath
	}
	data, err := host.ReadFile(path)
	if err != nil {
		return render.Routing{}
	}
	return render.StaticRouting(data)
}

func (in *Installer) prepareNativeTraefik(ctx context.Context, a *answers.Answers) ([]string, error) {
	acct, err := lookupNativeUser()
	if err != nil {
		return nil, err
	}
	if err := in.checkNativeFiles(a, false); err != nil {
		return nil, err
	}
	var missing, created []string
	for _, dir := range nativeTraefikDirs(a) {
		if host.SystemPath(dir) {
			return nil, fmt.Errorf("%s is a system directory, and tm does not mount it into the Traefik Manager container: choose a directory of its own", dir)
		}
		ok, err := ownedOrMissing(dir, acct)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, dir)
		}
	}
	for _, name := range []string{"config", "backups"} {
		dir := filepath.Join(a.Dir, name)
		ok, err := ownedOrMissing(dir, acct)
		if err != nil {
			return nil, err
		}
		if !ok {
			created = append(created, dir)
		}
	}
	for _, dir := range missing {
		if err := ensureOwned(ctx, dir, nativeUser); err != nil {
			return nil, err
		}
		in.UI.OK(dir + " created for " + nativeUser)
	}
	in.warnNativeFiles(a, acct)
	in.useServiceUser(nativeUser)
	return created, nil
}

func ownedOrMissing(dir string, acct host.Account) (bool, error) {
	info, err := statPath(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if writableByOthers(info) {
		return false, fmt.Errorf("%s already exists and every user on this host can write to it, and tm does not mount such a directory into the Traefik Manager container: remove write access for others (sudo chmod o-w %s), then run tm again", dir, dir)
	}
	if !writableDir(info, acct.UID, acct.GID) {
		return false, fmt.Errorf("%s already exists and the %s user (uid %d) cannot write to it, and tm does not change the owner of a directory it did not create: give it to %s (sudo chown -hR %s:%s %s) or make it writable for its group, then run tm again", dir, nativeUser, acct.UID, nativeUser, nativeUser, nativeUser, dir)
	}
	return true, nil
}

func (in *Installer) checkNativeFiles(a *answers.Answers, dryRun bool) error {
	files := []struct {
		on    bool
		field string
		path  string
	}{
		{a.Mounts.StaticConfig, "mounts.static_config_path", a.Mounts.StaticConfigPath},
		{a.Mounts.Certs, "mounts.acme_path", a.Mounts.AcmePath},
		{a.Mounts.AccessLogs, "mounts.access_log_path", a.Mounts.AccessLogPath},
	}
	for _, f := range files {
		if !f.on {
			continue
		}
		info, err := statPath(f.path)
		problem := ""
		switch {
		case errors.Is(err, fs.ErrNotExist):
			problem = "does not exist"
		case err != nil:
			problem = "cannot be checked (" + err.Error() + ")"
		case info.Link:
			problem = "is a symbolic link"
		case !info.Regular:
			problem = "is not a regular file"
		}
		if problem == "" {
			continue
		}
		msg := fmt.Sprintf("%s %s %s: tm mounts only an existing regular file there, set %s to the file Traefik uses, then run tm again", f.field, f.path, problem, f.field)
		if !dryRun {
			return errors.New(msg)
		}
		in.UI.Warn(msg + " (the install refuses this)")
	}
	return nil
}

func (in *Installer) warnNativeFiles(a *answers.Answers, acct host.Account) {
	files := []struct {
		on   bool
		path string
		bits fs.FileMode
		what string
	}{
		{a.Mounts.StaticConfig && a.Restart.Method != answers.RestartNone, a.Mounts.StaticConfigPath, 0o6, "save the static config"},
		{a.Mounts.Certs, a.Mounts.AcmePath, 0o4, "show certificates"},
		{a.Mounts.CertsWritable, a.Mounts.AcmePath, 0o6, "remove certificates"},
		{a.Mounts.AccessLogs, a.Mounts.AccessLogPath, 0o4, "read the access log"},
	}
	for _, f := range files {
		if !f.on {
			continue
		}
		info, err := statPath(f.path)
		if err != nil || !allows(info, acct.UID, acct.GID, f.bits) {
			in.UI.Warn(fmt.Sprintf("%s cannot be used by the %s user (uid %d), so Traefik Manager cannot %s", f.path, nativeUser, acct.UID, f.what))
		}
	}
}

func (in *Installer) ownCreated(ctx context.Context, dirs []string) error {
	if len(dirs) == 0 {
		return nil
	}
	acct, err := lookupNativeUser()
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if err := chownPath(ctx, dir, acct); err != nil {
			return fmt.Errorf("give %s to %s: %w", dir, nativeUser, err)
		}
	}
	return nil
}

func (in *Installer) enableRestartWatcher(ctx context.Context, a *answers.Answers) error {
	if err := systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if !a.UsesRestart() {
		return nil
	}
	if err := systemctl(ctx, "enable", "--now", restartPathUnit); err != nil {
		return err
	}
	in.UI.OK("Traefik restart watcher enabled (" + restartPathUnit + ")")
	return nil
}

type tmInspect struct {
	NetworkMode string
	Ports       map[string]any
	Env         []string
	User        string
}

var inspectTMContainer = func(ctx context.Context) (tmInspect, error) {
	out, err := outputCmd(host.DockerCommand(ctx, "inspect", "-f", "{{json .HostConfig.NetworkMode}}\n{{json .HostConfig.PortBindings}}\n{{json .Config.Env}}\n{{json .Config.User}}", tmContainer))
	if err != nil {
		return tmInspect{}, err
	}
	return parseTMContainer(out)
}

func parseTMContainer(out string) (tmInspect, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 {
		return tmInspect{}, fmt.Errorf("unexpected docker inspect output")
	}
	var c tmInspect
	for i, dst := range []any{&c.NetworkMode, &c.Ports, &c.Env, &c.User} {
		if err := json.Unmarshal([]byte(lines[i]), dst); err != nil {
			return tmInspect{}, fmt.Errorf("unexpected docker inspect output: %w", err)
		}
	}
	return c, nil
}

func (c tmInspect) env(name string) string {
	for _, e := range c.Env {
		if k, v, ok := strings.Cut(e, "="); ok && k == name {
			return v
		}
	}
	return ""
}

var dialable = func(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func nativeTraefikChecks(a *answers.Answers) []Check {
	var cached *tmInspect
	var cachedErr error
	get := func(ctx context.Context) (tmInspect, error) {
		if cached == nil && cachedErr == nil {
			c, err := inspectTMContainer(ctx)
			cached, cachedErr = &c, err
		}
		return *cached, cachedErr
	}
	bind := a.ManagerHostPort()
	checks := []Check{
		{Name: "no published ports, host network", Run: func(ctx context.Context) (bool, string) {
			c, err := get(ctx)
			if err != nil {
				return false, err.Error()
			}
			if c.NetworkMode != "host" {
				return false, "network mode is " + c.NetworkMode
			}
			if len(c.Ports) > 0 {
				return false, "the container publishes ports"
			}
			return true, "network_mode host"
		}, Advice: "tm reconfigure"},
		{Name: "traefik manager listens on 127.0.0.1 only", Run: func(ctx context.Context) (bool, string) {
			c, err := get(ctx)
			if err != nil {
				return false, err.Error()
			}
			if got := c.env("GUNICORN_BIND"); got != bind {
				return false, "GUNICORN_BIND is " + strconv.Quote(got)
			}
			if ip := primaryIP(); ip != "" && ip != "127.0.0.1" && dialable(net.JoinHostPort(ip, a.Access.Port)) {
				return false, "port " + a.Access.Port + " answers on " + ip
			}
			return true, bind
		}, Advice: "tm reconfigure"},
		{Name: "dynamic config dir writable by the container", Run: func(ctx context.Context) (bool, string) {
			return containerCanWrite(ctx, get, nativeDynamicDir(a))
		}, Advice: "sudo chown -hR " + nativeUser + ":" + nativeUser + " " + nativeDynamicDir(a)},
		{Name: "traefik api answers", Soft: true, Run: func(ctx context.Context) (bool, string) {
			h := probe(ctx, "http://127.0.0.1:"+a.Network.TraefikAPIPort+"/api/version", "")
			if !h.OK {
				return false, h.Err
			}
			return true, h.URL
		}, Advice: "check api.insecure or the traefik entry point on port " + a.Network.TraefikAPIPort + " in the Traefik static config"},
	}
	if a.UsesRestart() {
		dir := render.SignalDir(a)
		checks = append(checks,
			Check{Name: "signal dir writable by the container", Run: func(ctx context.Context) (bool, string) {
				return containerCanWrite(ctx, get, dir)
			}, Advice: "sudo chown -hR " + nativeUser + ":" + nativeUser + " " + dir},
			Check{Name: "restart watcher watches the signal file", Run: func(ctx context.Context) (bool, string) {
				data, err := host.ReadFile(render.RestartPathUnit)
				if err != nil {
					return false, err.Error()
				}
				for _, line := range strings.Split(string(data), "\n") {
					if strings.TrimSpace(line) == "PathExists="+a.Restart.SignalFile {
						return true, a.Restart.SignalFile
					}
				}
				return false, render.RestartPathUnit + " does not watch " + a.Restart.SignalFile
			}, Advice: "set PathExists=" + a.Restart.SignalFile + " in " + render.RestartPathUnit + ", then sudo systemctl daemon-reload && sudo systemctl restart " + restartPathUnit},
		)
	}
	return checks
}

func containerCanWrite(ctx context.Context, get func(context.Context) (tmInspect, error), dir string) (bool, string) {
	c, err := get(ctx)
	if err != nil {
		return false, err.Error()
	}
	uid, gid, ok := containerIDs(c.User)
	if !ok {
		return false, "the container user is " + strconv.Quote(c.User) + ", not a uid:gid"
	}
	info, err := statPath(dir)
	if err != nil {
		return false, err.Error()
	}
	if writableByOthers(info) {
		return false, dir + " is writable by every user on this host"
	}
	if !writableDir(info, uid, gid) {
		return false, fmt.Sprintf("%s is not writable by %d:%d", dir, uid, gid)
	}
	return true, dir
}

func (in *Installer) removeNativeRoute(st *state.State) {
	a := &st.Answers
	if a.Config.Layout != answers.LayoutDirectory {
		return
	}
	route := filepath.Join(a.Config.Dir, render.NativeRouteFile)
	want, ok := st.OwnedFiles[route]
	if !ok || st.Adopted {
		return
	}
	data, err := host.ReadFile(route)
	if err != nil {
		return
	}
	if state.Hash(data) != want {
		in.UI.Info(route + " was changed since tm wrote it, so it is left in place")
		return
	}
	if err := host.Remove(route, false); err != nil {
		in.UI.Warn("could not remove " + route + ": " + err.Error())
		return
	}
	in.UI.OK(route + " removed")
	if a.UsesRestart() {
		in.UI.Info(restartPathUnit + " is left enabled, it may serve other installs: sudo systemctl disable --now " + restartPathUnit + " to stop it")
	}
}
