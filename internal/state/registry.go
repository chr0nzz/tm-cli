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
	Installs  []string `yaml:"installs"`
	Forgotten []string `yaml:"forgotten,omitempty"`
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

func readRegistryFile() (registryFile, error) {
	p := registryPath()
	if !present(p) {
		return registryFile{}, nil
	}
	if err := host.CheckTrusted(p, false); err != nil {
		return registryFile{}, fmt.Errorf("%w: %w, so tm does not use this list of installs: check HOME and TM_REGISTRY, or pass --dir", errRegistry, err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return registryFile{}, fmt.Errorf("read %s: %w", p, err)
	}
	var f registryFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return registryFile{}, nil
	}
	f.Installs, f.Forgotten = dedup(f.Installs), dedup(f.Forgotten)
	return f, nil
}

func readRegistry() ([]string, error) {
	f, err := readRegistryFile()
	return f.Installs, err
}

func forgottenSystemStates() map[string]bool {
	f, err := readRegistryFile()
	out := map[string]bool{}
	if err != nil {
		return out
	}
	for _, p := range f.Forgotten {
		if p == nativeStatePath || p == agentBinaryStatePath {
			out[p] = true
		}
	}
	return out
}

func writeRegistry(paths []string) error {
	f, _ := readRegistryFile()
	return writeRegistryFile(paths, f.Forgotten)
}

func writeRegistryFile(paths, forgotten []string) error {
	p := registryPath()
	if paths == nil {
		paths = []string{}
	}
	data, err := yaml.Marshal(registryFile{Installs: paths, Forgotten: dedup(forgotten)})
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
	f, err := readRegistryFile()
	if errors.Is(err, errRegistry) {
		return nil
	}
	if err != nil {
		return err
	}
	forgotten := make([]string, 0, len(f.Forgotten))
	for _, p := range f.Forgotten {
		if p != path {
			forgotten = append(forgotten, p)
		}
	}
	listed := false
	for _, p := range f.Installs {
		if p == path {
			listed = true
		}
	}
	if listed && len(forgotten) == len(f.Forgotten) {
		return nil
	}
	if !listed {
		f.Installs = append(f.Installs, path)
	}
	return writeRegistryFile(f.Installs, forgotten)
}

func writeForgotten(keep, gone []string) error {
	f, err := readRegistryFile()
	if err != nil {
		return err
	}
	forgotten := f.Forgotten
	for _, p := range gone {
		if p == nativeStatePath || p == agentBinaryStatePath {
			forgotten = append(forgotten, p)
		}
	}
	return writeRegistryFile(keep, forgotten)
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
	return writeForgotten(keep, []string{path})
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
	return gone, writeForgotten(keep, gone)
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
