package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"path/filepath"
	"strings"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
)

const (
	trustedProxiesKey = render.TrustedProxiesKey
	trustedProxiesRef = "${" + trustedProxiesKey + ":-}"
	tmService         = "traefik-manager"
	envName           = ".env"
)

var networkSubnets = func(ctx context.Context, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerCallTimeout)
	defer cancel()
	out, err := host.DockerCommand(ctx, "network", "inspect", "--format", "{{range .IPAM.Config}}{{println .Subnet}}{{end}}", name).Output()
	return string(out), err
}

var (
	tmUnitPath = render.NativeUnitPath
	tmEnvPath  = render.NativeEnvPath
)

var serviceEnvironment = func(ctx context.Context) string {
	out, _ := outputCmd(host.Command(ctx, "systemctl", "show", "-p", "Environment", nativeUnit))
	return out
}

func composeTM(m answers.Mode) bool {
	return m == answers.ModeFull || m == answers.ModeTMDocker
}

func nativeTM(m answers.Mode) bool {
	return m == answers.ModeTMNative || m == answers.ModeFullNative
}

func parseSubnets(out string) (string, error) {
	var v4, v6 []string
	seen := map[string]bool{}
	for _, field := range strings.Fields(out) {
		p, err := netip.ParsePrefix(field)
		if err != nil {
			return "", fmt.Errorf("%q is not a subnet", field)
		}
		p = p.Masked()
		if p.Bits() == 0 {
			return "", fmt.Errorf("%s would trust every address", p)
		}
		s := p.String()
		if seen[s] {
			continue
		}
		seen[s] = true
		if p.Addr().Is4() {
			v4 = append(v4, s)
		} else {
			v6 = append(v6, s)
		}
	}
	if len(v4)+len(v6) == 0 {
		return "", errors.New("the network has no subnet")
	}
	return strings.Join(append(v4, v6...), ","), nil
}

func trustedProxiesValue(ctx context.Context, a *answers.Answers) (string, error) {
	if a.NativeTraefik() {
		return render.LoopbackProxies, nil
	}
	out, err := networkSubnets(ctx, a.Network.Name)
	if err != nil {
		return "", err
	}
	return parseSubnets(out)
}

func envHasKey(data []byte, key string) bool {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		if k, _, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == key {
			return true
		}
	}
	return false
}

func composeEnv(dir string) (base string, inBase bool, override bool) {
	if data, err := host.ReadFile(filepath.Join(dir, composeName)); err == nil {
		base, inBase, _ = state.ServiceEnv(data, tmService, trustedProxiesKey)
	}
	if p, err := composeOverride(dir); err == nil && p != "" {
		if data, err := host.ReadFile(p); err == nil {
			_, override, _ = state.ServiceEnv(data, tmService, trustedProxiesKey)
		}
	}
	return base, inBase, override
}

func (in *Installer) setTrustedProxies(ctx context.Context, a *answers.Answers, st *state.State) bool {
	if !composeTM(a.Mode) {
		return false
	}
	dir := a.Dir
	base, inBase, override := composeEnv(dir)
	if override || inBase && strings.TrimSpace(base) != trustedProxiesRef {
		in.UI.Info("TRUSTED_PROXIES is set in the compose file, tm leaves it as is")
		return false
	}
	if !inBase {
		in.UI.Warn("docker-compose.yml does not pass TRUSTED_PROXIES to traefik-manager, so tm does not set it: run tm reconfigure, or add " + trustedProxiesKey + "=" + trustedProxiesRef + " to its environment")
		return false
	}
	path := filepath.Join(dir, envName)
	data, err := host.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		in.UI.Warn("could not read " + path + ", TRUSTED_PROXIES is not set: " + err.Error())
		return false
	}
	if envHasKey(data, trustedProxiesKey) {
		return false
	}
	value, err := trustedProxiesValue(ctx, a)
	if err != nil {
		in.UI.Warn(fmt.Sprintf("could not read the subnet of the docker network %s (%v), so TRUSTED_PROXIES is not set and Traefik Manager keeps its built-in default: set %s in %s to your proxy's address, then run tm restart", a.Network.Name, err, trustedProxiesKey, path))
		return false
	}
	var b bytes.Buffer
	b.Write(data)
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		b.WriteByte('\n')
	}
	b.WriteString(trustedProxiesKey + "=" + render.EnvValue(value) + "\n")
	if err := host.WriteFile(path, b.Bytes(), 0o600); err != nil {
		in.UI.Warn("could not write " + path + ", TRUSTED_PROXIES is not set: " + err.Error())
		return false
	}
	if _, owned := st.OwnedFiles[envName]; owned {
		st.Own(envName, b.Bytes())
	}
	in.UI.OK("TRUSTED_PROXIES set to " + value + " in " + envName)
	return true
}

func (in *Installer) createThenTrust(ctx context.Context, a *answers.Answers, st *state.State) {
	in.UI.Step("Creating networks and containers")
	if err := in.compose(ctx, a.Dir, "up", "--no-start"); err != nil {
		in.UI.Warn("could not create the docker network " + a.Network.Name + " before the first start (" + err.Error() + "), so TRUSTED_PROXIES is not set and Traefik Manager keeps its built-in default: set " + trustedProxiesKey + " in " + filepath.Join(a.Dir, envName) + " to your proxy's address, then run tm restart")
		return
	}
	in.setTrustedProxies(ctx, a, st)
}

func (in *Installer) trustTMProxy(ctx context.Context, a *answers.Answers, st *state.State) error {
	if !in.setTrustedProxies(ctx, a, st) {
		return nil
	}
	in.UI.Step("Restarting Traefik Manager to apply TRUSTED_PROXIES")
	return in.compose(ctx, a.Dir, "up", "-d", tmService)
}

func (in *Installer) addComposeProxies(ctx context.Context, st *state.State) (bool, error) {
	a := st.Answers.Clone()
	_, inBase, override := composeEnv(st.Dir)
	if _, owned := st.OwnedFiles[composeName]; inBase || override || !owned {
		return false, nil
	}
	if err := composeUnchanged(st, a, false); err != nil {
		return false, nil
	}
	input := render.Input{Answers: a, User: host.CurrentUser()}
	if a.NativeTraefik() {
		var err error
		if input.ContainerUser, input.Routing, err = in.nativeTraefikInput(ctx, a, false); err != nil {
			return false, err
		}
	}
	out, err := render.Render(input)
	if err != nil {
		return false, err
	}
	if err := in.ensureProxySupport(ctx, a, out); err != nil {
		return false, err
	}
	for _, f := range out.Files {
		if f.Path != composeName {
			continue
		}
		if err := host.WriteFile(filepath.Join(st.Dir, f.Path), []byte(f.Content), f.Mode); err != nil {
			return false, err
		}
		st.Own(f.Path, []byte(f.Content))
		in.UI.OK(composeName + " now passes TRUSTED_PROXIES to traefik-manager")
		return true, nil
	}
	return false, nil
}

func (in *Installer) updateComposeProxies(ctx context.Context, st *state.State) error {
	if !composeTM(st.Mode) {
		return nil
	}
	added, err := in.addComposeProxies(ctx, st)
	if err != nil {
		return err
	}
	a := st.Answers.Clone()
	a.Dir = st.Dir
	if in.setTrustedProxies(ctx, a, st) || added {
		in.saveState(st)
	}
	return nil
}

func (in *Installer) saveState(st *state.State) {
	if err := st.Save(); err != nil {
		in.UI.Warn("could not save tm state: " + err.Error())
	}
}

func unitHasProxies(unit, env []byte, show string) bool {
	return bytes.Contains(unit, []byte(trustedProxiesKey+"=")) || strings.Contains(show, trustedProxiesKey+"=") || envHasKey(env, trustedProxiesKey)
}

func (in *Installer) updateUnitProxies(ctx context.Context, st *state.State) (bool, error) {
	if !nativeTM(st.Mode) {
		return false, nil
	}
	unit, err := host.ReadFile(tmUnitPath)
	if err != nil {
		return false, nil
	}
	env, _ := host.ReadFile(tmEnvPath)
	if unitHasProxies(unit, env, serviceEnvironment(ctx)) {
		return false, nil
	}
	if owned := st.OwnedFiles[render.NativeUnitPath]; st.Adopted || owned == "" || owned != state.Hash(unit) {
		in.UI.Warn(render.NativeUnitPath + " was not written by tm or was changed since, so tm does not add TRUSTED_PROXIES to it: run tm reconfigure, or add Environment=\"" + trustedProxiesKey + "=" + render.LoopbackProxies + "\" to it")
		return false, nil
	}
	a := st.Answers.Clone()
	user, err := in.runUser(ctx, a, &st.Answers)
	if err != nil {
		return false, err
	}
	out, err := render.Render(render.Input{Answers: a, User: user})
	if err != nil {
		return false, err
	}
	for _, f := range out.Files {
		if f.Path != render.NativeUnitPath {
			continue
		}
		if err := host.WriteFile(tmUnitPath, []byte(f.Content), f.Mode); err != nil {
			return false, err
		}
		st.Own(f.Path, []byte(f.Content))
		in.saveState(st)
		if err := systemctl(ctx, "daemon-reload"); err != nil {
			return false, err
		}
		in.UI.OK("TRUSTED_PROXIES set to " + render.LoopbackProxies + " in " + f.Path)
		return true, nil
	}
	return false, nil
}
