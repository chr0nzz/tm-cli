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
	out, perr := outputCmd(host.Privileged(context.Background(), "stat", "-c", "%u %g %f", "--", path))
	if perr != nil {
		if strings.Contains(perr.Error(), "No such file") {
			return pathInfo{}, fs.ErrNotExist
		}
		return pathInfo{}, err
	}
	return parseStat(out)
}

func parseStat(out string) (pathInfo, error) {
	f := strings.Fields(out)
	if len(f) != 3 {
		return pathInfo{}, fmt.Errorf("unexpected stat output %q", out)
	}
	uid, err1 := strconv.ParseUint(f[0], 10, 32)
	gid, err2 := strconv.ParseUint(f[1], 10, 32)
	mode, err3 := strconv.ParseUint(f[2], 16, 32)
	if err1 != nil || err2 != nil || err3 != nil {
		return pathInfo{}, fmt.Errorf("unexpected stat output %q", out)
	}
	kind := mode & syscall.S_IFMT
	return pathInfo{UID: uint32(uid), GID: uint32(gid), Perm: fs.FileMode(mode) & fs.ModePerm, Dir: kind == syscall.S_IFDIR, Link: kind == syscall.S_IFLNK, Regular: kind == syscall.S_IFREG}, nil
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
		if !acct.IsRoot() {
			if err := in.checkNativeAccess(a, acct, true); err != nil {
				return "", routing, err
			}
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
	if err := in.checkNativeAccess(a, acct, false); err != nil {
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

type nativeFile struct {
	name   string
	field  string
	path   string
	bits   fs.FileMode
	what   string
	refuse bool
	acme   bool
}

func nativeFiles(a *answers.Answers) []nativeFile {
	var out []nativeFile
	if a.Mounts.StaticConfig {
		if a.Restart.Method != answers.RestartNone {
			out = append(out, nativeFile{"static config writable by the container", "mounts.static_config_path", a.Mounts.StaticConfigPath, 0o6, "save the static config", true, false})
		} else {
			out = append(out, nativeFile{"static config readable by the container", "mounts.static_config_path", a.Mounts.StaticConfigPath, 0o4, "show the static config", false, false})
		}
	}
	if a.Mounts.Certs {
		if a.Mounts.CertsWritable {
			out = append(out, nativeFile{"acme.json writable by the container", "mounts.acme_path", a.Mounts.AcmePath, 0o6, "show and remove certificates", false, true})
		} else {
			out = append(out, nativeFile{"acme.json readable by the container", "mounts.acme_path", a.Mounts.AcmePath, 0o4, "show certificates", false, true})
		}
	}
	if a.Mounts.AccessLogs {
		out = append(out, nativeFile{"access log readable by the container", "mounts.access_log_path", a.Mounts.AccessLogPath, 0o4, "read the access log", false, false})
	}
	return out
}

func (f nativeFile) fix(info pathInfo, uid uint32) string {
	mode := "r"
	if f.bits&0o2 != 0 {
		mode = "rw"
	}
	if f.acme {
		if info.UID == uid {
			return "sudo chmod 600 " + f.path
		}
		return "Traefik needs " + f.path + " to stay mode 600, so only its owner can use it: when Traefik runs as root, give the file to " + nativeUser + " (sudo chown " + nativeUser + " " + f.path + "), otherwise set mounts.certs to false"
	}
	if info.UID == uid {
		return "sudo chmod u+" + mode + " " + f.path
	}
	return "sudo chgrp " + nativeUser + " " + f.path + " && sudo chmod g+" + mode + " " + f.path
}

func (in *Installer) checkNativeAccess(a *answers.Answers, acct host.Account, dryRun bool) error {
	for _, f := range nativeFiles(a) {
		info, err := statPath(f.path)
		if err != nil || allows(info, acct.UID, acct.GID, f.bits) {
			continue
		}
		verb := "read"
		if f.bits&0o2 != 0 {
			verb = "written"
		}
		msg := fmt.Sprintf("%s %s cannot be %s by the %s user (uid %d, gid %d) that runs the Traefik Manager container, so Traefik Manager cannot %s, and tm does not change a file it did not create: %s", f.field, f.path, verb, nativeUser, acct.UID, acct.GID, f.what, f.fix(info, acct.UID))
		if f.refuse {
			msg += ", then run tm again"
			if !dryRun {
				return errors.New(msg)
			}
			msg += " (the install refuses this)"
		}
		in.UI.Warn(msg)
	}
	return nil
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
	for _, f := range nativeFiles(a) {
		checks = append(checks, Check{Name: f.name, Soft: !f.refuse, Run: func(ctx context.Context) (bool, string) {
			return containerCanUse(ctx, get, f.path, f.bits)
		}, Advice: nativeFileAdvice(f)})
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

func nativeFileAdvice(f nativeFile) string {
	info, err := statPath(f.path)
	if err != nil {
		return "set " + f.field + " to the file Traefik uses"
	}
	acct, err := lookupNativeUser()
	if err != nil {
		return f.fix(info, ^uint32(0))
	}
	return f.fix(info, acct.UID)
}

func containerCanUse(ctx context.Context, get func(context.Context) (tmInspect, error), path string, bits fs.FileMode) (bool, string) {
	c, err := get(ctx)
	if err != nil {
		return false, err.Error()
	}
	uid, gid, ok := containerIDs(c.User)
	if !ok {
		return false, "the container user is " + strconv.Quote(c.User) + ", not a uid:gid"
	}
	info, err := statPath(path)
	if err != nil {
		return false, err.Error()
	}
	if info.Link || !info.Regular {
		return false, path + " is not a regular file"
	}
	if !allows(info, uid, gid, bits) {
		verb := "readable"
		if bits&0o2 != 0 {
			verb = "writable"
		}
		return false, fmt.Sprintf("%s is not %s by %d:%d", path, verb, uid, gid)
	}
	return true, path
}

func (in *Installer) recordNativeComponents(st *state.State) {
	a := &st.Answers
	if st.Traefik == nil {
		if t, err := detectTraefik(a.Restart.TraefikService); err != nil {
			in.UI.Info("tm does not update Traefik on this install: " + err.Error())
		} else {
			st.AdoptTraefik(t)
			in.UI.OK(fmt.Sprintf("Traefik at %s (unit %s) recorded: tm update traefik updates it", t.Binary, t.Unit))
		}
	}
	if st.CrowdSec == nil && a.CrowdSec.Mode == answers.CrowdSecConnect {
		if c, err := detectCrowdSec(); err == nil && hasCommand("cscli") {
			st.CrowdSec = c
			in.UI.OK("CrowdSec (unit " + c.Unit + ", package " + c.Package + ") recorded: tm update crowdsec updates it")
		}
	}
}

func nativeTraefikUnits(st *state.State) []string {
	var units []string
	if t := traefikRecord(st); t != nil && t.Unit != "" {
		units = append(units, t.Unit)
	}
	if c := crowdsecRecord(st); c != nil && c.Unit != "" {
		units = append(units, c.Unit)
	}
	return units
}

func nativeTraefikTarget(st *state.State, target string) (string, bool, error) {
	if !st.Answers.NativeTraefik() || target == "" {
		return "", false, nil
	}
	word := strings.TrimSuffix(target, ".service")
	var unit, name string
	switch word {
	case ComponentTraefik:
		name = "Traefik"
		if t := traefikRecord(st); t != nil {
			unit = t.Unit
		}
	case ComponentCrowdSec:
		name = "CrowdSec"
		if c := crowdsecRecord(st); c != nil {
			unit = c.Unit
		}
	default:
		for _, u := range nativeTraefikUnits(st) {
			if word == strings.TrimSuffix(u, ".service") {
				return u, true, nil
			}
		}
		return "", false, nil
	}
	if unit == "" {
		return "", true, fmt.Errorf("tm does not manage %s on this install: run tm update %s --adopt first", name, word)
	}
	return unit, true, nil
}

func (in *Installer) guardNativeRoute(a *answers.Answers, owned map[string]string, out *render.Output, dryRun bool) error {
	if a.Config.Layout != answers.LayoutDirectory {
		return nil
	}
	route := filepath.Join(a.Config.Dir, render.NativeRouteFile)
	next, ok := "", false
	for _, f := range out.Files {
		if f.Path == route {
			next, ok = f.Content, true
		}
	}
	if !ok {
		return nil
	}
	data, err := host.ReadFile(route)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", route, err)
	}
	if string(data) == next {
		return nil
	}
	want, written := owned[route]
	if written && state.Hash(data) == want {
		return nil
	}
	msg := route + " already exists and tm did not write it, so tm does not replace it"
	if written {
		msg = route + " was changed since tm wrote it, so tm does not rewrite it"
	}
	msg += ": keep your own routers and middlewares in another file in " + a.Config.Dir + ", list the middlewares for the Traefik Manager route in access.middlewares, then delete " + route + " and run tm again"
	if dryRun {
		in.UI.Warn(msg + " (the install refuses this)")
		return nil
	}
	return errors.New(msg)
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
