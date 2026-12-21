package installer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

type Installer struct {
	UI              *ui.UI
	Version         string
	Compose         []string
	Yes             bool
	Force           bool
	AllowUnverified bool
	Confirm         func(prompt string, def bool) (bool, error)
	AskProxies      func(q ProxiesQuestion) (ProxiesChoice, string, error)
	TempPassword    string
	TraefikVersion  string
	bouncer         render.BouncerPlan
	staticBackup    string
	serviceUser     string
	channel         string
	Images          ImageChange
}

func New(u *ui.UI, version string) *Installer {
	return &Installer{UI: u, Version: version}
}

type Options struct {
	DryRun    bool
	OutputDir string
}

var mkdirAll = host.MkdirAll

var ErrAborted = errors.New("aborted")

const traefikStaticRel = "traefik/traefik.yml"

func (in *Installer) Install(ctx context.Context, a *answers.Answers, opts Options) (*state.State, error) {
	if err := a.GenerateSecrets(); err != nil {
		return nil, err
	}
	static := in.readBouncerStatic(a)
	in.bouncer = render.Bouncer(a, static)
	user, err := in.runUser(ctx, a, nil)
	if err != nil {
		return nil, err
	}
	input := render.Input{Answers: a, User: user, Static: static}
	if a.NativeTraefik() {
		if input.ContainerUser, input.Routing, err = in.nativeTraefikInput(ctx, a, opts.DryRun); err != nil {
			return nil, err
		}
	}
	out, err := render.Render(input)
	if err != nil {
		return nil, err
	}
	if a.NativeTraefik() {
		if err := in.guardNativeRoute(a, nil, out, opts.DryRun); err != nil {
			return nil, err
		}
	}
	if opts.DryRun {
		in.staticBackup = ""
		return nil, in.dryRun(a, out, opts.OutputDir)
	}
	if a.Mode == answers.ModeTMNative && !a.Native.ServiceUser && isRootUser(user) {
		return nil, errInstallAsRoot
	}
	if a.Mode == answers.ModeTMNative || a.Mode == answers.ModeFullNative {
		in.useServiceUser(user)
		if err := checkInstallPaths(a, user); err != nil {
			return nil, err
		}
	}
	composeCmd := ""
	if a.Mode.IsDocker() {
		if len(in.Compose) == 0 {
			cmd, err := host.ComposeCommand()
			if err != nil {
				return nil, err
			}
			in.Compose = cmd
		}
		composeCmd = strings.Join(in.Compose, " ")
		if err := in.ensureProxySupport(ctx, a, out); err != nil {
			return nil, err
		}
	}
	st := state.New(a, in.Version, composeCmd)
	if nativeTM(a.Mode) {
		st.TrustedProxies = &state.TrustedProxies{Value: render.LoopbackProxies, Detected: true}
	}
	switch a.Mode {
	case answers.ModeFullNative:
		if err := in.installFullNative(ctx, a, out, st); err != nil {
			return nil, err
		}
	case answers.ModeTMNative:
		if err := in.installNative(ctx, a, out, st); err != nil {
			return nil, err
		}
	case answers.ModeAgentBinary:
		if err := in.installAgentBinary(ctx, a, out, st); err != nil {
			return nil, err
		}
	default:
		if err := in.installDocker(ctx, a, out, st); err != nil {
			return nil, err
		}
	}
	st.InstalledAt = time.Now().UTC()
	if err := st.Save(); err != nil {
		in.UI.Warn("could not save tm state: " + err.Error())
	}
	return st, nil
}

func (in *Installer) writeOutput(a *answers.Answers, out *render.Output, st *state.State, overwrite map[string]bool) error {
	in.backupStatic()
	base := a.Dir
	for _, d := range out.Dirs {
		p := resolvePath(base, d)
		make := mkdirAll
		if in.serviceOwned(a, p) {
			make = func(p string, _ os.FileMode) error { return in.mkdirAsService(p) }
		}
		if err := make(p, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", p, err)
		}
	}
	for _, f := range out.Files {
		p := resolvePath(base, f.Path)
		if f.CreateOnly && host.Exists(p) {
			continue
		}
		if f.Fill && host.Exists(p) {
			existing, err := in.readOutput(a, p)
			if err != nil {
				return fmt.Errorf("read %s: %w", p, err)
			}
			if !render.IsPlaceholder(existing) {
				in.UI.Warn(displayPath(base, f.Path) + " already has content, leaving it alone")
				continue
			}
		}
		if overwrite != nil && !f.CreateOnly {
			if keep, ok := overwrite[f.Path]; ok && !keep {
				continue
			}
		}
		mode := f.Mode
		if mode == 0 {
			mode = 0o644
		}
		write := func() error { return host.WriteFile(p, []byte(f.Content), mode) }
		if in.serviceOwned(a, p) {
			write = func() error { return in.writeAsService(p, f.Content, mode) }
		}
		if err := write(); err != nil {
			return fmt.Errorf("write %s: %w", p, err)
		}
		if !f.CreateOnly && !f.Fill && !f.Untracked {
			if st.OwnedFiles == nil {
				st.OwnedFiles = map[string]string{}
			}
			st.OwnedFiles[f.Path] = state.Hash([]byte(f.Content))
		}
		in.UI.OK(displayPath(base, f.Path) + " written")
	}
	return nil
}

func (in *Installer) readOutput(a *answers.Answers, p string) ([]byte, error) {
	if a.Mode == answers.ModeFullNative && in.serviceOwned(a, p) {
		data, _, err := host.ReadRegular(p)
		return data, err
	}
	return host.ReadFile(p)
}

func resolvePath(base, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}

func displayPath(base, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return p
}

func (in *Installer) dryRun(a *answers.Answers, out *render.Output, outputDir string) error {
	if outputDir == "" {
		if a.Mode.IsDocker() {
			outputDir = a.Dir
		} else {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			outputDir = wd
		}
	}
	in.UI.Step("Dry run - rendering to " + outputDir)
	for _, d := range out.Dirs {
		p := filepath.Join(outputDir, strings.TrimPrefix(d, "/"))
		if filepath.IsAbs(d) || a.Mode.IsDocker() {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		}
	}
	for _, f := range out.Files {
		p := filepath.Join(outputDir, strings.TrimPrefix(f.Path, "/"))
		mode := f.Mode
		if mode == 0 {
			mode = 0o644
		}
		if err := host.WriteAtomic(p, []byte(f.Content), mode); err != nil {
			return err
		}
		in.UI.OK(strings.TrimPrefix(f.Path, "/"))
	}
	in.UI.Blank()
	in.UI.Info("nothing was started, no services were touched")
	return nil
}

func (in *Installer) confirm(prompt string, def bool) (bool, error) {
	if in.Yes {
		return true, nil
	}
	if in.Confirm == nil {
		return def, nil
	}
	return in.Confirm(prompt, def)
}
