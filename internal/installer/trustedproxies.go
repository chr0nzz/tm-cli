package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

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

type ProxiesChoice int

const (
	ProxiesDetected ProxiesChoice = iota + 1
	ProxiesKeep
	ProxiesCustom
	ProxiesIgnore
)

type ProxiesQuestion struct {
	Detected string
}

type proxiesRun int

const (
	proxiesInstall proxiesRun = iota
	proxiesUpdate
	proxiesReconfigure
)

var networkSubnets = func(ctx context.Context, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerCallTimeout)
	defer cancel()
	out, err := host.DockerCommand(ctx, "network", "inspect", "--format", "{{range .IPAM.Config}}{{println .Subnet}}{{end}}", name).Output()
	return string(out), err
}

var privilegedEnvOwner uint32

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
		if err := answers.CheckProxyPrefix(p); err != nil {
			return "", err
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

func checkTMNetwork(dir, want string) error {
	data, err := host.ReadFile(filepath.Join(dir, composeName))
	if err != nil {
		return err
	}
	names, svcKey, err := state.ServiceNetworks(data, tmService)
	if err != nil {
		return err
	}
	if len(names) != 1 || names[0] != want {
		got := strings.Join(names, ", ")
		if got == "" {
			got = "no network"
		}
		return fmt.Errorf("%s joins %s, not %s", tmService, got, want)
	}
	override, err := composeOverride(dir)
	if err != nil {
		return err
	}
	if override == "" {
		return nil
	}
	data, err = host.ReadFile(override)
	if err != nil {
		return err
	}
	if changes, err := state.ChangesNetworks(data, tmService, svcKey); changes || err != nil {
		return fmt.Errorf("%s changes the networks of %s", filepath.Base(override), tmService)
	}
	return nil
}

func (in *Installer) detectProxies(ctx context.Context, a *answers.Answers) (string, error) {
	if a.NativeTraefik() {
		return render.LoopbackProxies, nil
	}
	if err := checkTMNetwork(a.Dir, a.Network.Name); err != nil {
		return "", err
	}
	out, err := networkSubnets(ctx, a.Network.Name)
	if err != nil {
		return "", err
	}
	return parseSubnets(out)
}

func envKey(line string) string {
	s := strings.TrimLeftFunc(line, unicode.IsSpace)
	if rest, ok := strings.CutPrefix(s, "export"); ok {
		if r, _ := utf8.DecodeRuneInString(rest); unicode.IsSpace(r) {
			s = strings.TrimLeftFunc(rest, unicode.IsSpace)
		}
	}
	if end := strings.IndexFunc(s, func(r rune) bool { return r == '=' || r == ':' || unicode.IsSpace(r) }); end >= 0 {
		return s[:end]
	}
	return s
}

func envKeyLines(lines []string, key string) []int {
	var idx []int
	for i, line := range lines {
		if envKey(line) == key {
			idx = append(idx, i)
		}
	}
	return idx
}

func envHasKey(data []byte, key string) bool {
	return len(envKeyLines(strings.Split(string(data), "\n"), key)) > 0
}

type envFile struct {
	data     []byte
	exists   bool
	mode     fs.FileMode
	uid, gid uint32
}

func readEnv(path string) (envFile, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return envFile{}, nil
	}
	if err != nil {
		return envFile{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.Mode().IsRegular() || st.Nlink != 1 {
		return envFile{}, fmt.Errorf("%s is a symlink or not a plain file, tm does not read or change it", path)
	}
	data, _, err := host.ReadRegular(path)
	if errors.Is(err, fs.ErrPermission) && !host.IsRoot() {
		if st.Uid != privilegedEnvOwner {
			return envFile{}, fmt.Errorf("%s cannot be read and is not owned by root, tm does not read it with sudo", path)
		}
		cmd := host.Privileged(context.Background(), "dd", "if="+path, "iflag=nofollow", "status=none")
		cmd.Stdin = os.Stdin
		if data, err = cmd.Output(); err != nil {
			err = fmt.Errorf("read %s: %w", path, err)
		}
	}
	if err != nil {
		return envFile{}, err
	}
	return envFile{data: data, exists: true, mode: fi.Mode().Perm(), uid: st.Uid, gid: st.Gid}, nil
}

func writeEnv(path string, f envFile, data []byte) error {
	if !f.exists {
		return host.WriteFile(path, data, 0o600)
	}
	return host.WriteFileOwned(path, data, f.mode, f.uid, f.gid)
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

func recordedDetected(st *state.State) bool {
	r := st.TrustedProxies
	return r != nil && r.Detected && r.Value != ""
}

func (in *Installer) chooseProxies(detected, how string) (string, *state.TrustedProxies, error) {
	if in.Yes || in.AskProxies == nil {
		msg := trustedProxiesKey + " is not set, Traefik Manager uses its built-in default"
		if detected != "" {
			msg += " (detected: " + detected + ")"
		}
		in.UI.Info(msg + ": to choose, run tm reconfigure in a terminal without --yes, or " + how)
		return "", nil, nil
	}
	choice, custom, err := in.AskProxies(ProxiesQuestion{Detected: detected})
	if err != nil {
		return "", nil, err
	}
	switch choice {
	case ProxiesDetected:
		if detected == "" {
			return "", nil, errors.New("no detected value to use")
		}
		return detected, &state.TrustedProxies{Value: detected, Detected: true}, nil
	case ProxiesKeep:
		return answers.V1TrustedProxies, &state.TrustedProxies{Value: answers.V1TrustedProxies}, nil
	case ProxiesCustom:
		v, err := answers.ParseTrustedProxies(custom)
		if err != nil {
			return "", nil, fmt.Errorf("%s: %w", trustedProxiesKey, err)
		}
		return v, &state.TrustedProxies{Value: v}, nil
	case ProxiesIgnore:
		in.UI.Info(trustedProxiesKey + " left unset, tm will not ask again")
		return "", &state.TrustedProxies{Ignore: true}, nil
	}
	return "", nil, fmt.Errorf("unknown %s choice %d", trustedProxiesKey, choice)
}

func (in *Installer) setTrustedProxies(ctx context.Context, a *answers.Answers, st *state.State, run proxiesRun) (bool, error) {
	if !composeTM(a.Mode) {
		return false, nil
	}
	quiet := run == proxiesUpdate
	if quiet && !recordedDetected(st) {
		return false, nil
	}
	dir := a.Dir
	base, inBase, override := composeEnv(dir)
	if override || inBase && strings.TrimSpace(base) != trustedProxiesRef {
		if !quiet {
			in.UI.Info("TRUSTED_PROXIES is set in the compose file, tm leaves it as is")
		}
		return false, nil
	}
	if !inBase {
		if !quiet {
			in.UI.Warn("docker-compose.yml does not pass TRUSTED_PROXIES to traefik-manager, so tm does not set it: run tm reconfigure, or add " + trustedProxiesKey + "=" + trustedProxiesRef + " to its environment")
		}
		return false, nil
	}
	path := filepath.Join(dir, envName)
	env, err := readEnv(path)
	if err != nil {
		in.UI.Warn(err.Error() + ", so " + trustedProxiesKey + " is not changed")
		return false, nil
	}
	if envHasKey(env.data, trustedProxiesKey) {
		if run == proxiesInstall {
			return false, nil
		}
		return in.refreshProxies(ctx, a, st, path, env)
	}
	if quiet {
		return false, nil
	}
	var value string
	var rec *state.TrustedProxies
	if run == proxiesInstall {
		if value, err = in.detectProxies(ctx, a); err != nil {
			in.UI.Warn(fmt.Sprintf("could not read the subnet of the docker network %s (%v), so TRUSTED_PROXIES is not set and Traefik Manager keeps its built-in default: set %s in %s to your proxy's address, then run tm restart", a.Network.Name, err, trustedProxiesKey, path))
			return false, nil
		}
		rec = &state.TrustedProxies{Value: value, Detected: true}
	} else {
		if st.TrustedProxies != nil && st.TrustedProxies.Ignore {
			return false, nil
		}
		detected, derr := in.detectProxies(ctx, a)
		if derr != nil {
			in.UI.Warn(fmt.Sprintf("could not read the subnet of the docker network %s (%v)", a.Network.Name, derr))
		}
		if value, rec, err = in.chooseProxies(detected, "add "+trustedProxiesKey+"=<addresses> to "+path+" and run tm restart"); err != nil || rec == nil {
			return false, err
		}
		if rec.Ignore {
			st.TrustedProxies = rec
			return false, nil
		}
	}
	var b bytes.Buffer
	b.Write(env.data)
	if len(env.data) > 0 && !bytes.HasSuffix(env.data, []byte("\n")) {
		b.WriteByte('\n')
	}
	b.WriteString(trustedProxiesKey + "=" + render.EnvValue(value) + "\n")
	if err := writeEnv(path, env, b.Bytes()); err != nil {
		in.UI.Warn("could not write " + path + ", TRUSTED_PROXIES is not set: " + err.Error())
		return false, nil
	}
	st.TrustedProxies = rec
	if _, owned := st.OwnedFiles[envName]; owned {
		st.Own(envName, b.Bytes())
	}
	in.UI.OK("TRUSTED_PROXIES set to " + value + " in " + envName)
	return true, nil
}

func (in *Installer) refreshProxies(ctx context.Context, a *answers.Answers, st *state.State, path string, env envFile) (bool, error) {
	if !recordedDetected(st) {
		return false, nil
	}
	old := st.TrustedProxies.Value
	lines := strings.Split(string(env.data), "\n")
	idx := envKeyLines(lines, trustedProxiesKey)
	if len(idx) != 1 || lines[idx[0]] != trustedProxiesKey+"="+render.EnvValue(old) {
		return false, nil
	}
	value, err := in.detectProxies(ctx, a)
	if err != nil {
		in.UI.Warn(fmt.Sprintf("could not read the subnet of the docker network %s (%v), so TRUSTED_PROXIES stays %s", a.Network.Name, err, old))
		return false, nil
	}
	if value == old {
		return false, nil
	}
	lines[idx[0]] = trustedProxiesKey + "=" + render.EnvValue(value)
	data := []byte(strings.Join(lines, "\n"))
	if err := writeEnv(path, env, data); err != nil {
		in.UI.Warn("could not write " + path + ", TRUSTED_PROXIES stays " + old + ": " + err.Error())
		return false, nil
	}
	st.TrustedProxies = &state.TrustedProxies{Value: value, Detected: true}
	if _, owned := st.OwnedFiles[envName]; owned {
		st.Own(envName, data)
	}
	in.UI.OK("TRUSTED_PROXIES changed from " + old + " to " + value + ", the subnet of " + a.Network.Name)
	return true, nil
}

func (in *Installer) createThenTrust(ctx context.Context, a *answers.Answers, st *state.State) {
	in.UI.Step("Creating networks and containers")
	if err := in.compose(ctx, a.Dir, "up", "--no-start"); err != nil {
		in.UI.Warn("could not create the docker network " + a.Network.Name + " before the first start (" + err.Error() + "), so TRUSTED_PROXIES is not set and Traefik Manager keeps its built-in default: set " + trustedProxiesKey + " in " + filepath.Join(a.Dir, envName) + " to your proxy's address, then run tm restart")
		return
	}
	_, _ = in.setTrustedProxies(ctx, a, st, proxiesInstall)
}

func (in *Installer) trustTMProxy(ctx context.Context, a *answers.Answers, st *state.State) error {
	changed, err := in.setTrustedProxies(ctx, a, st, proxiesReconfigure)
	if err != nil || !changed {
		return err
	}
	in.UI.Step("Restarting Traefik Manager to apply TRUSTED_PROXIES")
	return in.compose(ctx, a.Dir, "up", "-d", tmService)
}

func (in *Installer) updateComposeProxies(ctx context.Context, st *state.State) error {
	if !composeTM(st.Mode) {
		return nil
	}
	a := st.Answers.Clone()
	a.Dir = st.Dir
	changed, err := in.setTrustedProxies(ctx, a, st, proxiesUpdate)
	if err != nil {
		return err
	}
	if changed {
		in.saveState(st)
	}
	return nil
}

func (in *Installer) saveState(st *state.State) {
	if err := st.Save(); err != nil {
		in.UI.Warn("could not save tm state: " + err.Error())
	}
}

func unitHasProxies(env []byte, show string) bool {
	return strings.Contains(show, trustedProxiesKey+"=") || envHasKey(env, trustedProxiesKey)
}

func systemdWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	in, quote := false, rune(0)
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\\':
			if i+1 >= len(rs) {
				return nil, errors.New("a line ends with a backslash")
			}
			next := rs[i+1]
			if next != '\\' && next != '"' && next != '\'' {
				return nil, fmt.Errorf("unsupported escape \\%c", next)
			}
			cur.WriteRune(next)
			in = true
			i++
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, in = r, true
		case unicode.IsSpace(r):
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, errors.New("an unclosed quote")
	}
	if in {
		words = append(words, cur.String())
	}
	return words, nil
}

func unitProxies(unit []byte) (string, bool, error) {
	var value string
	found := false
	for _, raw := range strings.Split(string(unit), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == '#' || line[0] == ';' || !strings.Contains(line, trustedProxiesKey) {
			continue
		}
		key, rest, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "Environment" {
			return "", false, fmt.Errorf("%s is in a line tm cannot read", trustedProxiesKey)
		}
		words, err := systemdWords(rest)
		if err != nil {
			return "", false, fmt.Errorf("%s is in a line tm cannot read: %w", trustedProxiesKey, err)
		}
		for _, w := range words {
			if v, ok := strings.CutPrefix(w, trustedProxiesKey+"="); ok {
				value, found = strings.ReplaceAll(v, "%%", "%"), true
			}
		}
	}
	if !found {
		return "", false, nil
	}
	if err := answers.CheckTrustedProxies(value); err != nil {
		return "", false, err
	}
	return value, true, nil
}

func recordedNativeValue(v string) (string, bool) {
	if v == answers.V1TrustedProxies {
		return v, true
	}
	parsed, err := answers.ParseTrustedProxies(v)
	if err != nil || parsed != v {
		return "", false
	}
	return v, true
}

func (in *Installer) nativeProxiesInput(ctx context.Context, st *state.State) (string, bool, error) {
	unit, err := host.ReadFile(tmUnitPath)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return "", false, fmt.Errorf("%s: tm cannot read it to check %s: %w: fix the file, then run tm reconfigure again", tmUnitPath, trustedProxiesKey, err)
	}
	value, inUnit := "", false
	if !missing {
		if value, inUnit, err = unitProxies(unit); err != nil {
			return "", false, fmt.Errorf("%s: %w: move it to a drop-in with systemctl edit %s, then run tm reconfigure again", tmUnitPath, err, nativeUnit)
		}
	}
	if rec := st.TrustedProxies; rec != nil {
		saved, valid := "", rec.Ignore
		if !rec.Ignore && rec.Value != "" {
			if saved, valid = recordedNativeValue(rec.Value); !valid {
				in.UI.Warn("the " + trustedProxiesKey + " value in tm state is not a valid list, tm ignores it")
			}
		}
		if valid && inUnit && value != saved {
			in.UI.Warn(tmUnitPath + " sets " + trustedProxiesKey + "=" + value + ", which is not the value in tm state, so tm kept the unit's value")
			return value, false, nil
		}
		if valid {
			return saved, rec.Ignore, nil
		}
	}
	if missing {
		return "", true, nil
	}
	if inUnit {
		return value, false, nil
	}
	env, _ := host.ReadFile(tmEnvPath)
	if unitHasProxies(env, serviceEnvironment(ctx)) {
		return "", true, nil
	}
	value, rec, err := in.chooseProxies(render.LoopbackProxies, "add Environment=\""+trustedProxiesKey+"=<addresses>\" with systemctl edit "+nativeUnit)
	if err != nil {
		return "", false, err
	}
	if rec == nil {
		return "", true, nil
	}
	st.TrustedProxies = rec
	if rec.Ignore {
		return "", true, nil
	}
	return value, false, nil
}
