package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/chr0nzz/tm-cli/internal/host"
)

var errRegistry = errors.New("cannot use the registry")

type registryFile struct {
	Installs []string `yaml:"installs"`
}

func RegistryPath() string { return registryPath() }

func registryPath() string {
	if p := os.Getenv("TM_REGISTRY"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, herr := os.UserHomeDir()
		if herr != nil || home == "" {
			home = "/root"
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "tm", "installs.yml")
}

func readRegistry() ([]string, error) {
	p := registryPath()
	if !present(p) {
		return nil, nil
	}
	if err := host.CheckTrusted(p, false); err != nil {
		return nil, fmt.Errorf("%w: %w, so tm does not use this list of installs: check HOME and TM_REGISTRY, or pass --dir", errRegistry, err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	var f registryFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, nil
	}
	return dedup(f.Installs), nil
}

func writeRegistry(paths []string) error {
	p := registryPath()
	if paths == nil {
		paths = []string{}
	}
	data, err := yaml.Marshal(registryFile{Installs: paths})
	if err != nil {
		return fmt.Errorf("encode %s: %w", p, err)
	}
	if err := host.WriteAtomic(p, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", p, err)
	}
	return nil
}

func dedup(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func Registry() ([]string, error) {
	paths, err := readRegistry()
	if err != nil {
		return nil, err
	}
	var live []string
	for _, p := range paths {
		if exists(p) {
			live = append(live, p)
		}
	}
	if len(live) != len(paths) {
		if err := writeRegistry(live); err != nil {
			return nil, err
		}
	}
	return live, nil
}

func Register(path string) error {
	path = expandDir(path)
	paths, err := readRegistry()
	if errors.Is(err, errRegistry) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, p := range paths {
		if p == path {
			return nil
		}
	}
	return writeRegistry(append(paths, path))
}

func Unregister(path string) error {
	path = expandDir(path)
	paths, err := readRegistry()
	if err != nil {
		return err
	}
	keep := make([]string, 0, len(paths))
	for _, p := range paths {
		if p != path {
			keep = append(keep, p)
		}
	}
	if len(keep) == len(paths) {
		return nil
	}
	return writeRegistry(keep)
}

func Forget(path string) error {
	path = expandDir(path)
	paths, err := Registry()
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		paths = systemStates()
	}
	keep := make([]string, 0, len(paths))
	found := false
	for _, p := range paths {
		if p == path {
			found = true
			continue
		}
		keep = append(keep, p)
	}
	if !found {
		return fmt.Errorf("%w: %s is not in the list of known installs", ErrNotFound, path)
	}
	return writeRegistry(keep)
}

func ForgetDir(dir string) ([]string, error) {
	abs := expandDir(dir)
	paths, err := Registry()
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		paths = systemStates()
	}
	keep := make([]string, 0, len(paths))
	var gone []string
	for _, p := range paths {
		if recordsDir(p, abs) {
			gone = append(gone, p)
			continue
		}
		keep = append(keep, p)
	}
	if len(gone) == 0 {
		return nil, fmt.Errorf("%w: no install in %s is in the list of known installs", ErrNotFound, abs)
	}
	return gone, writeRegistry(keep)
}

func recordsDir(p, dir string) bool {
	parent := filepath.Dir(p)
	if p == nativeStatePath || p == agentBinaryStatePath {
		if sameDir(parent, dir) {
			return true
		}
		st, err := Load(p)
		return err == nil && st.Dir != "" && sameDir(st.Dir, dir)
	}
	return filepath.Base(p) == "state.yml" && filepath.Base(parent) == ".tm" && sameDir(filepath.Dir(parent), dir)
}
