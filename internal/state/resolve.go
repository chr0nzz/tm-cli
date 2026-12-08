package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

type Candidate struct {
	Path string
	Mode answers.Mode
	Dir  string
	Err  error
}

func (c Candidate) String() string {
	if c.Err != nil {
		return fmt.Sprintf("%s (unreadable: %v)", c.Path, c.Err)
	}
	if c.Dir != "" {
		return fmt.Sprintf("%-20s %s  (%s)", c.Mode, c.Dir, c.Path)
	}
	return fmt.Sprintf("%-20s %s", c.Mode, c.Path)
}

type AmbiguousError struct {
	Candidates []Candidate
}

func (e *AmbiguousError) Error() string {
	var b strings.Builder
	b.WriteString(ErrAmbiguous.Error())
	b.WriteString(", pass --dir or set TM_DIR:")
	for _, c := range e.Candidates {
		b.WriteString("\n  ")
		b.WriteString(c.String())
	}
	return b.String()
}

func (e *AmbiguousError) Unwrap() error { return ErrAmbiguous }

func (c Candidate) Selector() string {
	if c.Dir != "" {
		return c.Dir
	}
	parent := filepath.Dir(c.Path)
	if filepath.Base(parent) == ".tm" {
		return filepath.Dir(parent)
	}
	return parent
}

var errNothingHere = errors.New("nothing here")

func Resolve(dirFlag string) (*State, error) {
	dir := dirFlag
	if dir == "" {
		dir = os.Getenv("TM_DIR")
	}
	if dir != "" {
		abs := expandDir(dir)
		if !exists(abs) {
			return nil, fmt.Errorf("%w: %s does not exist", ErrNotFound, abs)
		}
		st, err := resolveDir(abs, false)
		if errors.Is(err, errNothingHere) {
			if p := systemStateIn(abs); p != "" {
				return Load(p)
			}
			return nil, fmt.Errorf("%w in %s: expected .tm/state.yml or a docker-compose.yml with traefik-manager or traefik-manager-agent", ErrNotFound, abs)
		}
		return st, err
	}
	cwd, err := os.Getwd()
	if err == nil {
		cwd, err = filepath.EvalSymlinks(cwd)
	}
	if err == nil {
		st, err := resolveDir(cwd, true)
		if err == nil {
			return st, nil
		}
		if !errors.Is(err, errNothingHere) {
			return nil, err
		}
	}
	paths, err := Registry()
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		paths = systemStates()
	}
	switch len(paths) {
	case 0:
		if unitStateForgotten() {
			return nil, fmt.Errorf("%w: run tm install or pass --dir", ErrNotFound)
		}
		if st, _, err := AdoptSystemd(); err == nil {
			return st, nil
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: run tm install or pass --dir", ErrNotFound)
	case 1:
		return Load(paths[0])
	}
	ae := &AmbiguousError{}
	for _, p := range paths {
		c := Candidate{Path: p}
		if st, err := Load(p); err != nil {
			c.Err = err
		} else {
			c.Mode, c.Dir = st.Mode, st.Dir
		}
		ae.Candidates = append(ae.Candidates, c)
	}
	return nil, ae
}

func systemStateIn(dir string) string {
	for _, p := range []string{nativeStatePath, agentBinaryStatePath} {
		if present(p) && sameDir(filepath.Dir(p), dir) {
			return p
		}
	}
	return ""
}

func unitStateForgotten() bool {
	forgotten := forgottenSystemStates()
	switch {
	case exists(nativeUnitPath):
		return forgotten[nativeStatePath]
	case exists(agentUnitPath):
		return forgotten[agentBinaryStatePath]
	}
	return false
}

func systemStates() []string {
	forgotten := forgottenSystemStates()
	var paths []string
	if present(nativeStatePath) {
		if !forgotten[nativeStatePath] {
			paths = append(paths, nativeStatePath)
		}
	} else if exists(nativeUnitPath) {
		return nil
	}
	if present(agentBinaryStatePath) && !forgotten[agentBinaryStatePath] {
		paths = append(paths, agentBinaryStatePath)
	}
	return paths
}

func usable(dir, name string, current bool) (bool, error) {
	if !current {
		return exists(filepath.Join(dir, name)), nil
	}
	file := filepath.Join(dir, name)
	if _, err := os.Lstat(file); err != nil {
		return false, nil
	}
	if err := checkTrusted(file, dedup([]string{dir, filepath.Dir(file)})...); err != nil {
		return false, fmt.Errorf("%w, so tm does not use the install in the current directory: check it and pass --dir %s, or run tm in another directory", err, dir)
	}
	return true, nil
}

func resolveDir(dir string, current bool) (*State, error) {
	name := filepath.Join(".tm", "state.yml")
	p := filepath.Join(dir, name)
	var local *State
	if found, err := usable(dir, name, current); err != nil {
		return nil, err
	} else if found {
		st, err := Load(p)
		if err != nil || !st.Adopted {
			return st, err
		}
		local = st
	}
	if st := installForDir(dir, p); st != nil {
		return st, nil
	}
	if local != nil {
		return local, nil
	}
	if found, err := usable(dir, composeFileName, current); err != nil {
		return nil, err
	} else if found {
		st, _, err := Adopt(dir)
		if err == nil {
			return notSystem(dir, st)
		}
		if !errors.Is(err, ErrNotAdoptable) {
			return nil, err
		}
	}
	return nil, errNothingHere
}

func notSystem(dir string, st *State) (*State, error) {
	for _, p := range []string{nativeStatePath, agentBinaryStatePath} {
		if !present(p) {
			continue
		}
		if _, err := Load(p); err != nil {
			return nil, fmt.Errorf("%w, so tm does not adopt the compose file in %s: fix or move that state file first", err, dir)
		}
	}
	unit, _, err := AdoptSystemd()
	if errors.Is(err, ErrNotFound) || err == nil && (unit.Dir == "" || !sameDir(unit.Dir, dir)) {
		return st, nil
	}
	if err == nil && present(unit.Path) {
		st, err := Load(unit.Path)
		if err == nil && st.Dir != "" && !sameDir(st.Dir, dir) {
			return nil, fmt.Errorf("%s records an install in %s, but the service runs from %s: fix one of them first", unit.Path, st.Dir, dir)
		}
		return st, err
	}
	return unit, err
}

func installForDir(dir, skip string) *State {
	paths, _ := Registry()
	paths = dedup(append(paths, nativeStatePath, agentBinaryStatePath))
	for _, p := range paths {
		if p == skip || !exists(p) {
			continue
		}
		st, err := Load(p)
		if err != nil || st.Dir == "" {
			continue
		}
		if sameDir(st.Dir, dir) {
			return st
		}
	}
	return nil
}

func sameDir(a, b string) bool {
	a, b = filepath.Clean(expandDir(a)), filepath.Clean(expandDir(b))
	if a == b {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA == nil && errB == nil && ra == rb {
		return true
	}
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}
