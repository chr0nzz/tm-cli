package installer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/ghrelease"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

const (
	ComponentAll      = "all"
	ComponentApp      = "app"
	ComponentTraefik  = "traefik"
	ComponentCrowdSec = "crowdsec"
)

var Components = []string{ComponentAll, ComponentApp, ComponentTraefik, ComponentCrowdSec}

var (
	runCmd         = host.Run
	outputCmd      = host.Output
	hasCommand     = host.HasCommand
	pathExists     = host.Exists
	writeBinary    = host.WriteFile
	hostArch       = host.Arch
	packageManager = host.PackageManager
	latestRelease  = ghrelease.LatestVersion
	lineRelease    = ghrelease.LatestInLine
	fetchTraefik   = ghrelease.FetchTraefikBinary
	detectTraefik  = state.DetectNativeTraefik
	detectCrowdSec = state.DetectNativeCrowdSec
	checkRootOnly  = host.CheckRootOnly
	isRoot         = host.IsRoot

	traefikReadyTimeout  = 30 * time.Second
	traefikSettle        = 5 * time.Second
	traefikRollbackLimit = 2 * time.Minute
	crowdsecReadyTimeout = 60 * time.Second
	statusLookupTimeout  = 8 * time.Second
	dockerLookupTimeout  = 30 * time.Second
)

type UpdateOptions struct {
	Component string
	Check     bool
	Major     bool
	Pin       string
	Unpin     bool
	Adopt     bool
	Hub       bool
}

func (o UpdateOptions) wants(c string) bool {
	return o.Component == "" || o.Component == ComponentAll || o.Component == c
}

func (o UpdateOptions) only(c string) bool { return o.Component == c }

func ValidComponent(c string) bool {
	for _, k := range Components {
		if k == c {
			return true
		}
	}
	return false
}

func systemctl(ctx context.Context, args ...string) error {
	return runCmd(host.Privileged(ctx, "systemctl", args...))
}

func unitActive(ctx context.Context, unit string) bool {
	out, _ := outputCmd(host.Command(ctx, "systemctl", "is-active", unit))
	return strings.TrimSpace(out) == "active"
}

func traefikRecord(st *state.State) *state.NativeTraefik {
	if st.Traefik == nil && st.Mode == answers.ModeFullNative {
		st.AdoptTraefik(&state.NativeTraefik{Binary: answers.TraefikBinaryPath, Unit: traefikUnit})
	}
	return st.Traefik
}

func traefikPing(st *state.State, t *state.NativeTraefik) string {
	if t.PingURL != "" || t.Adopted {
		if !loopbackURL(t.PingURL) {
			return ""
		}
		return t.PingURL
	}
	return "http://127.0.0.1:" + st.Answers.Network.TraefikAPIPort + "/ping"
}

func loopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.Port() == "" {
		return false
	}
	h := u.Hostname()
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func nativeComponents(st *state.State) bool {
	return !st.Mode.IsDocker() || st.Answers.NativeTraefik()
}

func traefikUnitName(st *state.State) string {
	if st.Answers.NativeTraefik() {
		return st.Answers.Restart.TraefikService
	}
	return ""
}

func crowdsecRecord(st *state.State) *state.NativeCrowdSec {
	if st.CrowdSec != nil {
		return st.CrowdSec
	}
	if st.Mode.IsSystemd() && st.Answers.CrowdSec.Mode == answers.CrowdSecInstall {
		return &state.NativeCrowdSec{Unit: crowdsecUnit, Package: crowdsecPackage}
	}
	return nil
}

func (in *Installer) adoptNative(st *state.State, opts UpdateOptions) error {
	if !nativeComponents(st) {
		return errors.New("--adopt is for Linux service and agent binary installs: Docker installs update Traefik and CrowdSec through their images")
	}
	if opts.only(ComponentApp) {
		return errors.New("--adopt applies to traefik and crowdsec, not to the app")
	}
	if opts.wants(ComponentTraefik) {
		if t := traefikRecord(st); t != nil {
			in.UI.OK("Traefik at " + t.Binary + " is already managed by tm")
		} else if t, err := detectTraefik(traefikUnitName(st)); err != nil {
			if opts.only(ComponentTraefik) {
				return fmt.Errorf("no native Traefik to adopt: %w", err)
			}
			in.UI.Info("no native Traefik found to adopt: " + err.Error())
		} else {
			st.AdoptTraefik(t)
			check := "the unit staying active, no ping endpoint found"
			if loopbackURL(t.PingURL) {
				check = t.PingURL
			}
			in.UI.OK(fmt.Sprintf("adopted Traefik at %s (unit %s, health check: %s)", t.Binary, t.Unit, check))
		}
	}
	if opts.wants(ComponentCrowdSec) {
		if c := crowdsecRecord(st); c != nil {
			in.UI.OK("CrowdSec is already managed by tm")
		} else if c, err := detectCrowdSec(); err != nil || !hasCommand("cscli") {
			if err == nil {
				err = errors.New("cscli is not on PATH")
			}
			if opts.only(ComponentCrowdSec) {
				return fmt.Errorf("no native CrowdSec to adopt: %w", err)
			}
			in.UI.Info("no native CrowdSec found to adopt: " + err.Error())
		} else {
			st.CrowdSec = c
			in.UI.OK("adopted CrowdSec (unit " + c.Unit + ", package " + c.Package + ")")
		}
	}
	return nil
}

func (in *Installer) applyPin(st *state.State, opts UpdateOptions) error {
	if opts.Pin == "" && !opts.Unpin {
		return nil
	}
	if opts.Pin != "" && opts.Unpin {
		return errors.New("--pin cannot be combined with --unpin")
	}
	if opts.Component != ComponentTraefik {
		return errors.New("--pin and --unpin apply to Traefik: run tm update traefik --pin VERSION")
	}
	if !nativeComponents(st) {
		return errors.New("a Docker install pins Traefik through the image tag in docker-compose.yml")
	}
	t := traefikRecord(st)
	if t == nil {
		return errors.New("tm does not manage a Traefik binary on this install: run tm update traefik --adopt first")
	}
	if opts.Unpin {
		t.Pin = ""
		in.UI.OK("Traefik pin removed, updates follow the newest release in the installed major version")
		return nil
	}
	pin, ok := ghrelease.PinLabel(opts.Pin)
	if !ok {
		return fmt.Errorf("--pin %q is not a version: use v3, v3.8 or v3.8.1", opts.Pin)
	}
	t.Pin = pin
	in.UI.OK("Traefik pinned to " + t.Pin)
	return nil
}

func (in *Installer) UpdateComponents(ctx context.Context, st *state.State, opts UpdateOptions) error {
	if opts.Component == "" {
		opts.Component = ComponentAll
	}
	if !ValidComponent(opts.Component) {
		return fmt.Errorf("unknown component %q: use %s", opts.Component, strings.Join(Components, ", "))
	}
	if err := in.prepare(st); err != nil {
		return err
	}
	if opts.Adopt {
		if err := in.adoptNative(st, opts); err != nil {
			return err
		}
	}
	if err := in.applyPin(st, opts); err != nil {
		return err
	}
	if opts.Check {
		in.noteBuildPending(st)
		in.PrintComponents(ctx, st, opts.Major)
		return nil
	}
	if st.Mode.IsDocker() {
		if opts.wants(ComponentApp) {
			if err := in.updateComposeProxies(ctx, st); err != nil {
				return err
			}
		}
		if !st.Answers.NativeTraefik() {
			return in.updateDockerComponents(ctx, st, opts)
		}
		return in.updateNativeTraefikComponents(ctx, st, opts)
	}
	updated, answered, unit := false, false, false
	if opts.wants(ComponentApp) {
		var err error
		if unit, err = in.updateUnitProxies(ctx, st); err != nil {
			return err
		}
		answered = in.answersDirectly(ctx, st)
		if updated, err = in.updateApp(ctx, st); err != nil {
			return err
		}
		if unit && !updated {
			if err := systemctl(ctx, "restart", nativeUnit); err != nil {
				return err
			}
			in.UI.OK("traefik-manager restarted")
		}
	}
	if err := in.updateNativeParts(ctx, st, opts); err != nil {
		return err
	}
	if updated {
		return in.checkUpdated(ctx, st, answered, "")
	}
	if opts.wants(ComponentApp) {
		in.waitHealthy(ctx, st, 30*time.Second)
	}
	return interrupted(ctx)
}

func (in *Installer) updateNativeTraefikComponents(ctx context.Context, st *state.State, opts UpdateOptions) error {
	if opts.wants(ComponentApp) {
		app := opts
		app.Component, app.Hub = ComponentApp, false
		if err := in.updateDockerComponents(ctx, st, app); err != nil {
			return err
		}
	}
	if err := in.updateNativeParts(ctx, st, opts); err != nil {
		return err
	}
	return interrupted(ctx)
}

func (in *Installer) updateNativeParts(ctx context.Context, st *state.State, opts UpdateOptions) error {
	if opts.wants(ComponentTraefik) {
		if t := traefikRecord(st); t != nil {
			if err := in.UpdateTraefikBinary(ctx, st, t, opts.Major); err != nil {
				return err
			}
		} else if err := in.unmanaged(st, ComponentTraefik, opts); err != nil {
			return err
		}
	}
	if opts.wants(ComponentCrowdSec) {
		if c := crowdsecRecord(st); c != nil {
			if err := in.UpdateCrowdSecPackage(ctx, c, opts.Hub); err != nil {
				if !opts.only(ComponentCrowdSec) && errors.Is(err, host.ErrPartialUpgrade) {
					in.UI.Warn(err.Error())
				} else {
					return err
				}
			}
		} else if err := in.unmanaged(st, ComponentCrowdSec, opts); err != nil {
			return err
		}
	}
	return nil
}

func (in *Installer) unmanaged(st *state.State, component string, opts UpdateOptions) error {
	var found string
	switch component {
	case ComponentTraefik:
		if t, err := detectTraefik(traefikUnitName(st)); err == nil {
			found = "a native Traefik at " + t.Binary + " (unit " + t.Unit + ")"
		}
	case ComponentCrowdSec:
		if _, err := detectCrowdSec(); err == nil {
			found = "a native CrowdSec (unit crowdsec)"
		}
	}
	if !opts.only(component) {
		if found != "" {
			in.UI.Info(found + " runs here but tm does not manage it: tm update " + component + " --adopt brings it under tm")
		}
		return nil
	}
	if found != "" {
		return fmt.Errorf("%s runs here but tm did not install it: run tm update %s --adopt to let tm update it", found, component)
	}
	return fmt.Errorf("tm does not manage %s on this install", component)
}

func (in *Installer) updateApp(ctx context.Context, st *state.State) (bool, error) {
	switch st.Mode {
	case answers.ModeFullNative, answers.ModeTMNative:
		return in.updateNative(ctx, st)
	case answers.ModeAgentBinary:
		return in.updateAgentBinary(ctx, st)
	}
	return false, nil
}

var errTraefikUnknown = errors.New("the installed Traefik version is unknown")

type traefikPlan struct {
	Current  string
	Target   string
	Held     string
	UpToDate bool
	Pinned   bool
}

func planTraefik(ctx context.Context, current, pin string, allowMajor bool) (traefikPlan, error) {
	p := traefikPlan{Current: current}
	cv, haveCurrent := ghrelease.ParseVersion(current)
	if pin != "" {
		pv, ok := ghrelease.ParseVersion(pin)
		if !ok {
			return p, fmt.Errorf("pinned Traefik version %q is not a version", pin)
		}
		p.Pinned = true
		if pv.Exact() {
			p.Target = pv.String()
		} else {
			tag, err := lineRelease(ctx, ghrelease.TraefikRepo, pv)
			if err != nil {
				return p, err
			}
			p.Target = tag
		}
	} else {
		latest, err := latestRelease(ctx, ghrelease.TraefikRepo)
		if err != nil {
			return p, err
		}
		if !haveCurrent && !allowMajor {
			return p, fmt.Errorf("%w, so tm cannot tell whether %s is a new major version or an older release: run tm update traefik --major to install it anyway, or pin a version with --pin", errTraefikUnknown, latest)
		}
		p.Target = latest
		lv, ok := ghrelease.ParseVersion(latest)
		if ok && haveCurrent && lv.Major > cv.Major && !allowMajor {
			p.Held = latest
			line, _ := ghrelease.ParseVersion(fmt.Sprintf("v%d", cv.Major))
			tag, err := lineRelease(ctx, ghrelease.TraefikRepo, line)
			if err != nil {
				return p, err
			}
			p.Target = tag
		}
	}
	tv, ok := ghrelease.ParseVersion(p.Target)
	if !ok {
		return p, fmt.Errorf("traefik release %q is not a version", p.Target)
	}
	if haveCurrent {
		c := ghrelease.CompareVersions(tv, cv)
		p.UpToDate = c == 0 || (c < 0 && !p.Pinned)
	}
	return p, nil
}

func traefikVersionOf(ctx context.Context, bin string) string {
	out, err := outputCmd(host.Command(ctx, bin, "version"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "Version:")
		if !ok {
			continue
		}
		if v = strings.TrimSpace(v); v == "" {
			return ""
		}
		if !strings.HasPrefix(v, "v") {
			v = "v" + v
		}
		return v
	}
	return ""
}

func fileCaps(ctx context.Context, bin string) string {
	if !hasCommand("getcap") {
		return ""
	}
	out, err := outputCmd(host.Command(ctx, "getcap", bin))
	if err != nil {
		return ""
	}
	out = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), bin))
	return strings.TrimSpace(strings.TrimPrefix(out, "="))
}

func (in *Installer) UpdateTraefikBinary(ctx context.Context, st *state.State, t *state.NativeTraefik, allowMajor bool) error {
	if err := t.Check(); err != nil {
		return err
	}
	if err := checkTraefikRootOnly(t.Binary); err != nil {
		return err
	}
	in.UI.Step("Checking for a new Traefik release")
	current := traefikVersionOf(ctx, t.Binary)
	if current == "" {
		current = st.TraefikVersion
	}
	plan, err := planTraefik(ctx, current, t.Pin, allowMajor)
	if err != nil {
		return err
	}
	if plan.Held != "" {
		in.UI.Info("Traefik " + plan.Held + " is a new major version, tm stays on " + plan.Target + " until you run tm update traefik --major")
	}
	if plan.UpToDate {
		st.TraefikVersion = current
		if plan.Pinned {
			in.UI.OK("Traefik " + current + " matches the pin " + t.Pin)
		} else {
			in.UI.OK("Traefik " + current + " is already the newest release")
		}
		return nil
	}
	if err := in.replaceTraefik(ctx, st, in.healthCheckFor(ctx, t), plan.Target); err != nil {
		return err
	}
	if current == "" {
		in.UI.OK("Traefik updated to " + plan.Target)
	} else {
		in.UI.OK("Traefik updated from " + current + " to " + plan.Target)
	}
	st.TraefikVersion = plan.Target
	return nil
}

func (in *Installer) healthCheckFor(ctx context.Context, t *state.NativeTraefik) *state.NativeTraefik {
	if !t.Adopted {
		return t
	}
	if d, err := detectTraefik(t.Unit); err == nil && d.Binary == t.Binary && d.PingURL != t.PingURL {
		if d.PingURL == "" {
			in.UI.Info("Traefik no longer has a ping endpoint, tm checks that " + t.Unit + " stays active instead")
		} else if loopbackURL(d.PingURL) {
			in.UI.Info("Traefik answers ping on " + d.PingURL + " now, tm uses that")
		} else {
			in.UI.Info("Traefik answers ping on " + d.PingURL + " now, which is not on this host, so tm checks that " + t.Unit + " stays active instead")
		}
		t.PingURL = d.PingURL
	}
	if !loopbackURL(t.PingURL) || probe(ctx, t.PingURL, "").OK {
		return t
	}
	in.UI.Info(t.PingURL + " does not answer before the update, so tm checks that " + t.Unit + " stays active instead")
	check := *t
	check.PingURL = ""
	return &check
}

func checkTraefikFolders(bin string) error {
	for d := filepath.Dir(bin); ; d = filepath.Dir(d) {
		if err := checkRootOnly(d, true); err != nil {
			return fmt.Errorf("tm only replaces %s when root alone can change it and its folders: %w", bin, err)
		}
		if d == "/" || d == "." {
			return nil
		}
	}
}

func checkTraefikRootOnly(bin string) error {
	if err := checkTraefikFolders(bin); err != nil {
		return err
	}
	if pathExists(bin) {
		if err := checkRootOnly(bin, false); err != nil {
			return fmt.Errorf("tm only replaces %s when root alone can change it and its folders: %w", bin, err)
		}
	}
	return nil
}

func traefikVersionLabel(ctx context.Context, bin string) string {
	if isRoot() && checkTraefikRootOnly(bin) != nil {
		return traefikNotRootOwned
	}
	return traefikVersionOf(ctx, bin)
}

const traefikNotRootOwned = "unknown (binary not root-owned)"

func packagePaths(bin string) []string {
	paths := []string{bin}
	for _, p := range [][2]string{{"/usr/bin/", "/bin/"}, {"/usr/sbin/", "/sbin/"}} {
		if rest, ok := strings.CutPrefix(bin, p[0]); ok {
			paths = append(paths, p[1]+rest)
		} else if rest, ok := strings.CutPrefix(bin, p[1]); ok {
			paths = append(paths, p[0]+rest)
		}
	}
	return paths
}

func packageOwner(ctx context.Context, bin string) string {
	for _, p := range packagePaths(bin) {
		if pkg := packageOwnerOf(ctx, p); pkg != "" {
			return pkg
		}
	}
	return ""
}

func packageOwnerOf(ctx context.Context, bin string) string {
	if hasCommand("dpkg") {
		if out, err := outputCmd(host.Command(ctx, "dpkg", "-S", bin)); err == nil {
			for _, line := range strings.Split(out, "\n") {
				pkgs, path, ok := strings.Cut(line, ": ")
				if ok && strings.TrimSpace(path) == bin && !strings.HasPrefix(pkgs, "diversion by") {
					return strings.TrimSpace(pkgs)
				}
			}
		}
	}
	for _, q := range [][]string{{"rpm", "-qf", "--queryformat", "%{NAME}\n"}, {"pacman", "-Qqo"}} {
		if !hasCommand(q[0]) {
			continue
		}
		out, err := outputCmd(host.Command(ctx, q[0], append(q[1:], bin)...))
		if name, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); err == nil && name != "" {
			return strings.TrimSpace(name)
		}
	}
	return ""
}

func checkTraefikBinary(ctx context.Context, bin string) error {
	if err := checkTraefikRootOnly(bin); err != nil {
		return err
	}
	if pkg := packageOwner(ctx, bin); pkg != "" {
		return fmt.Errorf("%s belongs to the %s package: update it with the package manager", bin, pkg)
	}
	return nil
}

func (in *Installer) replaceTraefik(ctx context.Context, st *state.State, t *state.NativeTraefik, target string) error {
	if err := checkTraefikBinary(ctx, t.Binary); err != nil {
		return err
	}
	arch, err := hostArch()
	if err != nil {
		return err
	}
	data, err := fetchTraefik(ctx, target, arch)
	if err != nil {
		return err
	}
	bin := t.Binary
	prev, next := bin+".prev", bin+".new"
	caps := fileCaps(ctx, bin)
	hadPrevious := pathExists(bin)
	if hadPrevious {
		if err := runCmd(host.Privileged(ctx, "cp", "-a", "--remove-destination", bin, prev)); err != nil {
			return fmt.Errorf("keep a copy of %s: %w", bin, err)
		}
	}
	if err := writeBinary(next, data, 0o755); err != nil {
		return err
	}
	if hadPrevious {
		if err := runCmd(host.Privileged(ctx, "chown", "--reference="+prev, next)); err != nil {
			return err
		}
	}
	if caps != "" {
		if err := runCmd(host.Privileged(ctx, "setcap", caps, next)); err != nil {
			return fmt.Errorf("restore the file capabilities %s on %s: %w", caps, bin, err)
		}
	}
	if err := runCmd(host.Privileged(ctx, "mv", "-f", next, bin)); err != nil {
		return err
	}
	if err := systemctl(ctx, "restart", t.Unit); err != nil {
		return in.rollbackTraefik(ctx, st, t, target, caps, hadPrevious, err)
	}
	if err := in.traefikHealthy(ctx, st, t, target); err != nil {
		return in.rollbackTraefik(ctx, st, t, target, caps, hadPrevious, err)
	}
	return nil
}

func (in *Installer) traefikHealthy(ctx context.Context, st *state.State, t *state.NativeTraefik, target string) error {
	if got := traefikVersionOf(ctx, t.Binary); got != "" && got != target {
		return fmt.Errorf("%s reports %s, expected %s", t.Binary, got, target)
	}
	if url := traefikPing(st, t); url != "" {
		deadline := time.Now().Add(traefikReadyTimeout)
		for {
			if probe(ctx, url, "").OK {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("%s did not answer within %s", url, traefikReadyTimeout)
			}
			if !sleep(ctx, time.Second) {
				return ctx.Err()
			}
		}
	}
	if !sleep(ctx, traefikSettle) {
		return ctx.Err()
	}
	if !unitActive(ctx, t.Unit) {
		return fmt.Errorf("%s is not active %s after the restart", t.Unit, traefikSettle)
	}
	return nil
}

func (in *Installer) rollbackTraefik(ctx context.Context, st *state.State, t *state.NativeTraefik, target, caps string, hadPrevious bool, cause error) error {
	bin := t.Binary
	prev, next := bin+".prev", bin+".new"
	if !hadPrevious {
		return fmt.Errorf("traefik %s is not healthy and no previous binary was kept to roll back to: %w", target, cause)
	}
	if err := checkTraefikFolders(bin); err != nil {
		return fmt.Errorf("traefik %s is not healthy and %w: %w", target, err, cause)
	}
	if err := checkRootOnly(prev, false); err != nil {
		return fmt.Errorf("traefik %s is not healthy and %s cannot be restored (%v): %w", target, prev, err, cause)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), traefikRollbackLimit)
	defer cancel()
	if errors.Is(cause, context.Canceled) {
		in.UI.Warn("Traefik update to " + target + " was interrupted, restoring the previous binary")
	} else {
		in.UI.Warn("Traefik " + target + " is not healthy, restoring the previous binary")
	}
	restore := [][]string{{"cp", "-a", "--remove-destination", prev, next}}
	if caps != "" {
		restore = append(restore, []string{"setcap", caps, next})
	}
	restore = append(restore, []string{"mv", "-f", next, bin})
	for _, step := range restore {
		if err := runCmd(host.Privileged(ctx, step[0], step[1:]...)); err != nil {
			return fmt.Errorf("traefik %s is not healthy and restoring %s failed (%v): %w", target, prev, err, cause)
		}
	}
	if err := systemctl(ctx, "restart", t.Unit); err != nil {
		return fmt.Errorf("traefik %s is not healthy and the restart on the previous binary failed (%v): %w", target, err, cause)
	}
	prevVersion := traefikVersionOf(ctx, bin)
	if err := in.traefikHealthy(ctx, st, t, prevVersion); err != nil {
		return fmt.Errorf("traefik %s is not healthy and the restored binary is not healthy either (%v), check tm logs %s: %w", target, err, t.Unit, cause)
	}
	in.UI.OK("Previous Traefik binary restored and healthy")
	if errors.Is(cause, context.Canceled) {
		return fmt.Errorf("traefik %s update was interrupted, so the previous binary was restored and is running again: %w", target, cause)
	}
	return fmt.Errorf("traefik %s failed its health check, so the previous binary was restored and is running again: %w", target, cause)
}

func crowdsecVersion(ctx context.Context) string {
	out, err := outputCmd(host.Command(ctx, "cscli", "version"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "version") {
			v = strings.TrimSpace(v)
			if i := strings.IndexAny(v, "-+ "); i > 0 {
				v = v[:i]
			}
			return v
		}
	}
	return ""
}

func (in *Installer) UpdateCrowdSecPackage(ctx context.Context, c *state.NativeCrowdSec, hub bool) error {
	if err := c.Check(); err != nil {
		return err
	}
	in.UI.Step("Updating CrowdSec")
	pm, err := packageManager()
	if err != nil {
		return err
	}
	args, err := host.UpgradePackageArgs(pm, c.Package)
	if err != nil {
		if errors.Is(err, host.ErrPartialUpgrade) {
			return fmt.Errorf("%w: update CrowdSec with a full system upgrade (sudo pacman -Syu), then run tm update crowdsec --check", err)
		}
		return err
	}
	before := crowdsecVersion(ctx)
	if pm == "apt-get" {
		if err := runCmd(host.Privileged(ctx, "apt-get", "update", "-qq")); err != nil {
			return err
		}
	}
	if err := runCmd(host.Privileged(ctx, args[0], args[1:]...)); err != nil {
		return fmt.Errorf("upgrade the %s package: %w", c.Package, err)
	}
	after := crowdsecVersion(ctx)
	changed := after != before
	if changed {
		if err := systemctl(ctx, "restart", c.Unit); err != nil {
			return err
		}
	}
	if hub {
		for _, step := range [][]string{{"cscli", "hub", "update"}, {"cscli", "hub", "upgrade"}} {
			if err := runCmd(host.Privileged(ctx, step[0], step[1:]...)); err != nil {
				return fmt.Errorf("%s: %w", strings.Join(step, " "), err)
			}
		}
		in.UI.OK("CrowdSec hub index and items upgraded")
		if !changed {
			if err := systemctl(ctx, "reload", c.Unit); err != nil {
				if err := systemctl(ctx, "restart", c.Unit); err != nil {
					return err
				}
			}
		}
	}
	if !in.waitCrowdSecReady(ctx, crowdsecReadyTimeout) {
		return fmt.Errorf("crowdsec %s is installed but cscli lapi status does not answer, check tm logs %s", after, c.Unit)
	}
	switch {
	case changed && before != "":
		in.UI.OK("CrowdSec updated from " + before + " to " + after)
	case changed:
		in.UI.OK("CrowdSec updated to " + after)
	default:
		in.UI.OK("CrowdSec " + after + " is already the newest packaged version")
	}
	return nil
}

func (in *Installer) composeImages(st *state.State) map[string]string {
	data, err := host.ReadFile(in.composeFile(st))
	if err != nil {
		return nil
	}
	images, err := state.ServiceImages(data)
	if err != nil {
		return nil
	}
	return images
}

func composeService(images map[string]string, component string) (string, string) {
	if img, ok := images[component]; ok {
		return component, img
	}
	names := make([]string, 0, len(images))
	for name := range images {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if imageBase(images[name]) == component {
			return name, images[name]
		}
	}
	return "", ""
}

func imageBase(image string) string {
	name := image
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	slash := strings.LastIndex(name, "/")
	if i := strings.LastIndex(name, ":"); i > slash {
		name = name[:i]
	}
	return name[slash+1:]
}

func pinnedTag(image string) string {
	if strings.Contains(image, "@") {
		return image[strings.Index(image, "@")+1:]
	}
	tag := state.ImageTag(image)
	if tag == "" || tag == "latest" || strings.Contains(tag, "$") {
		return ""
	}
	return tag
}

func (in *Installer) updateDockerComponents(ctx context.Context, st *state.State, opts UpdateOptions) error {
	images := in.composeImages(st)
	var services []string
	held := ""
	for _, c := range []string{ComponentTraefik, ComponentCrowdSec} {
		if !opts.wants(c) {
			continue
		}
		svc, img := composeService(images, c)
		if svc == "" {
			if opts.only(c) {
				return fmt.Errorf("%s is not part of this install's docker-compose.yml, so tm does not update it", c)
			}
			continue
		}
		if tag := pinnedTag(img); tag != "" {
			in.UI.Warn(fmt.Sprintf("%s is pinned to %s in docker-compose.yml, so a pull keeps that version: change the tag to move to a newer release", svc, img))
		}
		if c == ComponentTraefik {
			if hold := in.traefikImageHold(ctx, st, svc, img, opts.Major); hold != "" {
				in.UI.Info(hold)
				held = svc
				if opts.only(c) {
					return nil
				}
				continue
			}
		}
		services = append(services, svc)
	}
	if opts.only(ComponentApp) {
		for _, name := range []string{"traefik-manager", "traefik-manager-agent"} {
			if svc, _ := composeService(images, name); svc != "" {
				services = append(services, svc)
			}
		}
		if len(services) == 0 {
			return errors.New("no traefik-manager or traefik-manager-agent service in docker-compose.yml")
		}
	}
	pull, up := []string{"pull"}, []string{"up", "-d"}
	if !opts.only(ComponentAll) {
		pull = append(pull, services...)
		up = append(up, services...)
	} else if held != "" {
		pull = append(pull, servicesExcept(images, held)...)
	}
	answered := false
	if opts.wants(ComponentApp) {
		answered = in.answersDirectly(ctx, st)
	}
	in.UI.Step("Pulling images")
	if err := in.compose(ctx, st.Dir, pull...); err != nil {
		return err
	}
	var before string
	var known error
	if opts.wants(ComponentApp) {
		before, known = in.appContainer(ctx, st, images)
	}
	in.UI.Step("Recreating services")
	if err := in.compose(ctx, st.Dir, up...); err != nil {
		return err
	}
	in.UI.OK("Services updated")
	if opts.Hub && opts.wants(ComponentCrowdSec) {
		if svc, _ := composeService(images, ComponentCrowdSec); svc != "" {
			for _, step := range [][]string{{"cscli", "hub", "update"}, {"cscli", "hub", "upgrade"}} {
				if err := in.compose(ctx, st.Dir, append([]string{"exec", "-T", svc}, step...)...); err != nil {
					return err
				}
			}
			in.UI.OK("CrowdSec hub index and items upgraded")
		}
	}
	if opts.wants(ComponentApp) {
		if now, err := in.appContainer(ctx, st, images); known == nil && err == nil && now != before {
			return in.checkUpdated(ctx, st, answered, now)
		}
		in.waitHealthy(ctx, st, 30*time.Second)
	}
	return interrupted(ctx)
}

func servicesExcept(images map[string]string, skip string) []string {
	var out []string
	for name, img := range images {
		if name != skip && img != "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func floatingTag(image string) bool {
	if strings.Contains(image, "@") {
		return false
	}
	tag := state.ImageTag(image)
	return tag == "" || tag == "latest"
}

func imageRepo(image string) string {
	slash := strings.LastIndex(image, "/")
	if i := strings.LastIndex(image, ":"); i > slash {
		return image[:i]
	}
	return image
}

func (in *Installer) runningTraefik(ctx context.Context, st *state.State, svc string) string {
	ctx, cancel := context.WithTimeout(ctx, dockerLookupTimeout)
	defer cancel()
	out, err := in.composeCmd(ctx, st.Dir, "ps", "-a", "-q", svc).Output()
	ids := strings.Fields(string(out))
	if err != nil || len(ids) != 1 {
		return ""
	}
	label, err := host.DockerCommand(ctx, "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.version"}}`, ids[0]).Output()
	if err != nil {
		return ""
	}
	v, ok := ghrelease.ParseVersion(strings.TrimSpace(string(label)))
	if !ok || !v.Exact() {
		return ""
	}
	return v.String()
}

func (in *Installer) traefikImageHold(ctx context.Context, st *state.State, svc, image string, allowMajor bool) string {
	if allowMajor || !floatingTag(image) {
		return ""
	}
	line := imageRepo(image) + ":v3"
	current := in.runningTraefik(ctx, st, svc)
	cv, ok := ghrelease.ParseVersion(current)
	if !ok {
		return fmt.Sprintf("the running Traefik version is unknown, so tm does not pull %s, which can be a new major version: set a major tag such as %s in docker-compose.yml, or run tm update traefik --major", image, line)
	}
	line = fmt.Sprintf("%s:v%d", imageRepo(image), cv.Major)
	latest, err := latestRelease(ctx, ghrelease.TraefikRepo)
	lv, ok := ghrelease.ParseVersion(latest)
	if err != nil || !ok {
		return fmt.Sprintf("the newest Traefik release could not be looked up, so tm does not pull %s, which can be a new major version: set the image to %s in docker-compose.yml, or run tm update traefik --major", image, line)
	}
	if lv.Major > cv.Major {
		return fmt.Sprintf("Traefik %s is a new major version, so tm keeps %s on %s: set the image to %s in docker-compose.yml to keep getting v%d updates, or run tm update traefik --major", latest, svc, current, line, cv.Major)
	}
	return ""
}

type ComponentReport struct {
	Name      string
	Source    string
	Installed string
	Latest    string
	Note      string
	Available bool
}

func (in *Installer) ComponentReports(ctx context.Context, st *state.State, allowMajor bool) []ComponentReport {
	var out []ComponentReport
	if st.Mode.IsDocker() {
		images := in.composeImages(st)
		for _, c := range []struct{ key, name string }{{ComponentTraefik, "Traefik"}, {ComponentCrowdSec, "CrowdSec"}} {
			svc, img := composeService(images, c.key)
			if svc == "" {
				continue
			}
			r := ComponentReport{Name: c.name, Installed: img}
			if tag := pinnedTag(img); tag != "" {
				r.Note = "pinned in docker-compose.yml"
			} else if c.key == ComponentTraefik && in.traefikImageHold(ctx, st, svc, img, allowMajor) != "" {
				r.Note = "held on the installed major version, tm update traefik --major pulls the newest " + img
			} else {
				r.Note = "tm update pulls the newest " + img
			}
			out = append(out, r)
		}
		if r, ok := customImageReport(st, images); ok {
			out = append(out, r)
		}
		if !st.Answers.NativeTraefik() {
			return out
		}
	}
	if t := traefikRecord(st); t != nil {
		r := ComponentReport{Name: "Traefik", Source: t.Binary + " (unit " + t.Unit + ")"}
		r.Installed = traefikVersionLabel(ctx, t.Binary)
		current := r.Installed
		if current == "" || current == traefikNotRootOwned {
			current = st.TraefikVersion
		}
		if r.Installed == "" {
			r.Installed = current
		}
		plan, err := planTraefik(ctx, current, t.Pin, allowMajor)
		switch {
		case errors.Is(err, errTraefikUnknown):
			r.Note = "installed version unknown, tm update traefik --major installs the newest release"
		case err != nil:
			r.Note = "latest unknown: " + err.Error()
		default:
			r.Latest = plan.Target
			r.Available = !plan.UpToDate
			var notes []string
			if t.Pin != "" {
				notes = append(notes, "pinned to "+t.Pin)
			}
			if plan.Held != "" {
				notes = append(notes, plan.Held+" needs --major")
			}
			r.Note = strings.Join(notes, ", ")
		}
		out = append(out, r)
	} else if t, err := detectTraefik(traefikUnitName(st)); err == nil {
		out = append(out, ComponentReport{Name: "Traefik", Source: t.Binary + " (unit " + t.Unit + ")", Installed: traefikVersionLabel(ctx, t.Binary), Note: "not managed by tm, tm update traefik --adopt"})
	}
	if c := crowdsecRecord(st); c != nil {
		out = append(out, crowdsecReport(ctx, c, ""))
	} else if _, err := detectCrowdSec(); err == nil && hasCommand("cscli") {
		out = append(out, crowdsecReport(ctx, &state.NativeCrowdSec{Unit: crowdsecUnit, Package: crowdsecPackage}, "not managed by tm, tm update crowdsec --adopt"))
	}
	return out
}

func crowdsecReport(ctx context.Context, c *state.NativeCrowdSec, note string) ComponentReport {
	r := ComponentReport{Name: "CrowdSec", Source: "package " + c.Package + " (unit " + c.Unit + ")", Installed: crowdsecVersion(ctx), Note: note}
	pm, err := packageManager()
	if err != nil {
		return r
	}
	args := host.CandidateVersionArgs(pm, c.Package)
	if args == nil {
		if r.Note == "" {
			r.Note = "tm update crowdsec upgrades it through " + pm
		}
		return r
	}
	out, _ := outputCmd(host.Command(ctx, args[0], args[1:]...))
	installed, candidate := host.ParseCandidateVersion(pm, c.Package, out)
	switch pm {
	case "apt-get":
		if candidate != "" {
			r.Latest = candidate
			r.Available = installed != "" && host.CompareDebVersions(candidate, installed) > 0
			if installed != "" && host.CompareDebVersions(candidate, installed) < 0 {
				r.Latest = ""
				notes := []string{"the package source offers the older " + candidate}
				if r.Note != "" {
					notes = append([]string{r.Note}, notes...)
				}
				r.Note = strings.Join(notes, ", ")
			}
			if installed != "" {
				r.Source += ", package " + installed
			}
		}
	default:
		if candidate != "" {
			r.Latest = candidate
			r.Available = true
		}
	}
	return r
}

func (in *Installer) PrintComponents(ctx context.Context, st *state.State, allowMajor bool) {
	lookup, cancel := context.WithTimeout(ctx, statusLookupTimeout)
	defer cancel()
	reports := in.ComponentReports(lookup, st, allowMajor)
	if len(reports) == 0 {
		return
	}
	u := in.UI
	u.Heading("Components")
	for _, r := range reports {
		u.KV(r.Name, componentLine(r))
	}
}

func componentLine(r ComponentReport) string {
	line := r.Installed
	if line == "" {
		line = "version unknown"
	}
	if r.Latest != "" {
		if r.Available {
			line += "  " + ui.WarnStyle.Render("update available: "+r.Latest)
		} else {
			line += "  " + ui.OKStyle.Render("up to date")
		}
	}
	var muted []string
	if r.Note != "" {
		muted = append(muted, r.Note)
	}
	if r.Source != "" {
		muted = append(muted, r.Source)
	}
	if len(muted) > 0 {
		line += "  " + ui.MutedStyle.Render(strings.Join(muted, ", "))
	}
	return line
}
