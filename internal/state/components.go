package state

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"gopkg.in/yaml.v3"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

type NativeTraefik struct {
	Binary     string `yaml:"binary"`
	Unit       string `yaml:"unit"`
	ConfigFile string `yaml:"config_file,omitempty"`
	PingURL    string `yaml:"ping_url,omitempty"`
	Pin        string `yaml:"pin,omitempty"`
	Adopted    bool   `yaml:"adopted,omitempty"`
}

type NativeCrowdSec struct {
	Unit    string `yaml:"unit"`
	Package string `yaml:"package"`
	Adopted bool   `yaml:"adopted,omitempty"`
}

func (t *NativeTraefik) Check() error {
	if !answers.ValidServiceName(t.Unit) {
		return fmt.Errorf("native_traefik.unit %q is not a service unit name", t.Unit)
	}
	if !filepath.IsAbs(t.Binary) || filepath.Clean(t.Binary) != t.Binary || filepath.Base(t.Binary) != "traefik" || strings.ContainsAny(t.Binary, "*?[\\\x00\n") {
		return fmt.Errorf("native_traefik.binary %q must be an absolute path to a file named traefik", t.Binary)
	}
	return nil
}

var (
	lstat    = os.Lstat
	readlink = os.Readlink
)

var mergedUsrDirs = map[string]string{"/bin": "/usr/bin", "/sbin": "/usr/sbin"}

func MergedUsrPath(bin string) string {
	dir := filepath.Dir(bin)
	usr, ok := mergedUsrDirs[dir]
	if !ok {
		return bin
	}
	fi, err := lstat(dir)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return bin
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 {
		return bin
	}
	target, err := readlink(dir)
	if err != nil {
		return bin
	}
	target = strings.TrimSuffix(target, "/")
	if target != strings.TrimPrefix(usr, "/") && target != usr {
		return bin
	}
	return filepath.Join(usr, filepath.Base(bin))
}

func (c *NativeCrowdSec) Check() error {
	if !answers.ValidServiceName(c.Unit) {
		return fmt.Errorf("native_crowdsec.unit %q is not a service unit name", c.Unit)
	}
	if !answers.ValidServiceName(c.Package) {
		return fmt.Errorf("native_crowdsec.package %q is not a package name", c.Package)
	}
	return nil
}

var unitDirs = []string{"/etc/systemd/system", "/usr/lib/systemd/system", "/lib/systemd/system"}

var defaultStaticConfigs = []string{"/etc/traefik/traefik.yml", "/etc/traefik/traefik.yaml", "/etc/traefik/traefik.toml"}

func findUnit(name string) (string, []byte, bool) {
	for _, dir := range unitDirs {
		p := filepath.Join(dir, name+".service")
		if !exists(p) {
			continue
		}
		data, err := readFile(p)
		if err != nil {
			continue
		}
		return p, data, true
	}
	return "", nil, false
}

func DetectNativeTraefik(unitName string) (*NativeTraefik, error) {
	unitName = strings.TrimSuffix(unitName, ".service")
	if unitName == "" {
		unitName = "traefik"
	}
	if strings.ContainsAny(unitName, "/\x00") || strings.HasPrefix(unitName, ".") || strings.HasSuffix(unitName, "@") || !answers.ValidServiceName(unitName) {
		return nil, fmt.Errorf("%q is not a unit name", unitName)
	}
	unitPath, data, ok := findUnit(unitName)
	prefix, instance, template := strings.Cut(unitName, "@")
	if !ok && template && instance != "" {
		unitPath, data, ok = findUnit(prefix + "@")
	}
	if !ok {
		return nil, fmt.Errorf("%w: no %s.service unit in %s", ErrNotFound, unitName, strings.Join(unitDirs, ", "))
	}
	if template {
		data = []byte(strings.NewReplacer("%i", instance, "%I", instance).Replace(string(data)))
	}
	args := splitQuoted(parseUnit(data).first("ExecStart"))
	if len(args) == 0 {
		return nil, fmt.Errorf("%s has no ExecStart", unitPath)
	}
	bin := strings.TrimLeft(args[0], "@-:+!")
	if !filepath.IsAbs(bin) {
		return nil, fmt.Errorf("%s starts %q, tm needs an absolute path to the Traefik binary", unitPath, bin)
	}
	bin = MergedUsrPath(filepath.Clean(bin))
	if !exists(bin) {
		return nil, fmt.Errorf("%s starts %s, which does not exist", unitPath, bin)
	}
	if filepath.Base(bin) != "traefik" {
		return nil, fmt.Errorf("%s starts %s, which does not look like a Traefik binary", unitPath, bin)
	}
	flags := parseFlags(args[1:])
	cfg := flags["configfile"]
	if cfg == "" {
		for _, p := range defaultStaticConfigs {
			if exists(p) {
				cfg = p
				break
			}
		}
	}
	t := &NativeTraefik{Binary: bin, Unit: unitName, ConfigFile: cfg, Adopted: true}
	t.PingURL = pingURL(cfg, flags)
	if err := t.Check(); err != nil {
		return nil, fmt.Errorf("%s: %w", unitPath, err)
	}
	return t, nil
}

func parseFlags(args []string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		k = strings.ToLower(k)
		if !ok {
			if k == "configfile" && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				v = args[i+1]
				i++
			} else {
				v = "true"
			}
		}
		out[k] = v
	}
	return out
}

type staticPing struct {
	ping       bool
	entryPoint string
	addresses  map[string]string
}

func readStaticPing(path string) staticPing {
	sp := staticPing{addresses: map[string]string{}}
	if path == "" || strings.HasSuffix(path, ".toml") {
		return sp
	}
	data, err := readFile(path)
	if err != nil {
		return sp
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return sp
	}
	for k, v := range doc {
		switch strings.ToLower(k) {
		case "ping":
			sp.ping = v != false
			if m, ok := v.(map[string]any); ok {
				for pk, pv := range m {
					if strings.EqualFold(pk, "entrypoint") {
						sp.entryPoint = fmt.Sprint(pv)
					}
				}
			}
		case "entrypoints":
			m, _ := v.(map[string]any)
			for name, ep := range m {
				em, _ := ep.(map[string]any)
				for ek, ev := range em {
					if strings.EqualFold(ek, "address") {
						sp.addresses[strings.ToLower(name)] = fmt.Sprint(ev)
					}
				}
			}
		}
	}
	return sp
}

func pingURL(configFile string, flags map[string]string) string {
	sp := readStaticPing(configFile)
	for k, v := range flags {
		switch {
		case k == "ping":
			sp.ping = v != "false"
		case k == "ping.entrypoint":
			sp.ping = true
			sp.entryPoint = v
		case strings.HasPrefix(k, "entrypoints.") && strings.HasSuffix(k, ".address"):
			name := strings.TrimSuffix(strings.TrimPrefix(k, "entrypoints."), ".address")
			sp.addresses[name] = v
		}
	}
	if !sp.ping {
		return ""
	}
	ep := strings.ToLower(sp.entryPoint)
	if ep == "" {
		ep = "traefik"
	}
	addr, ok := sp.addresses[ep]
	if !ok {
		if ep != "traefik" {
			return ""
		}
		addr = ":8080"
	}
	h, port, err := net.SplitHostPort(strings.SplitN(addr, "/", 2)[0])
	if err != nil || port == "" {
		return ""
	}
	if h == "" || h == "0.0.0.0" || h == "::" {
		h = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(h, port) + "/ping"
}

func DetectNativeCrowdSec() (*NativeCrowdSec, error) {
	if _, _, ok := findUnit("crowdsec"); !ok {
		return nil, fmt.Errorf("%w: no crowdsec.service unit in %s", ErrNotFound, strings.Join(unitDirs, ", "))
	}
	return &NativeCrowdSec{Unit: "crowdsec", Package: "crowdsec", Adopted: true}, nil
}

func ImageTag(image string) string { return imageTag(image) }

func ServiceImages(data []byte) (map[string]string, error) {
	c, err := parseCompose(data)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for name, s := range c.Services {
		if s != nil {
			out[name] = s.Image
		}
	}
	return out, nil
}
