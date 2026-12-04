package installer

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
)

const (
	nativeRepo      = "https://github.com/chr0nzz/traefik-manager.git"
	nativeUser      = "traefik-manager"
	nativeUnit      = "traefik-manager"
	restartPathUnit = "traefik-restart.path"
)

func (in *Installer) cloneOrPullNative(ctx context.Context, a *answers.Answers, builder string) error {
	dir := a.Native.InstallDir
	if err := ensureOwned(ctx, dir, builder); err != nil {
		return err
	}
	checkout, err := checkInstallDir(dir)
	if err != nil {
		return err
	}
	if checkout {
		in.UI.Warn(dir + " already exists. Pulling latest changes.")
		if err := in.runBuild(ctx, builder, dir, "git", "-C", dir, "pull"); err != nil {
			return err
		}
	} else if err := in.runBuild(ctx, builder, dir, "git", "clone", "--branch", a.GitBranch(), nativeRepo, dir); err != nil {
		return err
	}
	in.UI.OK("Repository cloned to " + dir)
	return nil
}

func (in *Installer) ensureNativeUser(ctx context.Context) error {
	if userExists(nativeUser) {
		in.UI.OK("System user " + nativeUser + " already exists")
		return nil
	}
	if err := addSystemUser(ctx, nativeUser); err != nil {
		return err
	}
	in.UI.OK("System user " + nativeUser + " created")
	return nil
}

func (in *Installer) installNative(ctx context.Context, a *answers.Answers, out *render.Output, st *state.State) error {
	in.UI.Step("Installing Traefik Manager")
	dir := a.Native.InstallDir
	builder, err := in.installBuilder(ctx, a)
	if err != nil {
		return err
	}
	if err := ensureOwned(ctx, a.Native.DataDir, builder); err != nil {
		return err
	}
	in.prepareSignalDir(ctx, a, builder)
	if err := in.cloneOrPullNative(ctx, a, builder); err != nil {
		return err
	}
	if err := in.buildNativeVenv(ctx, dir, builder); err != nil {
		return err
	}
	if err := in.installCrowdSecPackage(ctx, a); err != nil {
		return err
	}
	if a.Native.ServiceUser && a.Mounts.StaticConfig && a.Restart.Method == answers.RestartSocket {
		if err := addUserToGroup(ctx, nativeUser, "docker"); err != nil {
			in.UI.Warn("could not add " + nativeUser + " to the docker group: " + err.Error())
		}
	}
	if err := in.writeOutput(a, out, st, nil); err != nil {
		return err
	}
	in.registerCrowdSecNative(ctx, a)
	in.reloadCrowdSec(ctx, a)
	if err := host.Systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if a.Mounts.StaticConfig && a.Restart.TraefikSystemd {
		if err := host.Systemctl(ctx, "enable", "--now", restartPathUnit); err != nil {
			return err
		}
		in.UI.OK("Traefik restart watcher enabled (" + restartPathUnit + ")")
	}
	if err := host.Systemctl(ctx, "enable", "--now", nativeUnit); err != nil {
		return err
	}
	in.UI.OK("Service enabled and started")
	in.TempPassword = in.fetchPasswordNative(ctx)
	return nil
}

func (in *Installer) buildNativeVenv(ctx context.Context, dir, builder string) error {
	venv := filepath.Join(dir, "venv")
	if err := in.runBuild(ctx, builder, dir, "python3", "-m", "venv", venv); err != nil {
		return fmt.Errorf("create venv: %w", err)
	}
	if err := in.runBuild(ctx, builder, dir, filepath.Join(venv, "bin", "pip"), "install", "-q", "--no-cache-dir", "-r", filepath.Join(dir, "requirements.txt"), "gunicorn"); err != nil {
		return fmt.Errorf("install python dependencies: %w", err)
	}
	in.UI.OK("Python dependencies installed")
	if err := in.runBuild(ctx, builder, dir, "bash", filepath.Join(dir, "scripts", "setup-assets.sh")); err != nil {
		return fmt.Errorf("build assets: %w", err)
	}
	in.UI.OK("Vendor assets and Tailwind CSS built")
	return nil
}

func (in *Installer) updateNative(ctx context.Context, st *state.State) (bool, error) {
	a := st.Answers.Clone()
	if in.channel != "" {
		a.Channel = in.channel
	}
	dir := a.Native.InstallDir
	in.UI.Step("Updating Traefik Manager in " + dir)
	builder, err := in.buildUser(ctx, a)
	if err != nil {
		return false, err
	}
	branch := a.GitBranch()
	before := in.gitHead(ctx, builder, dir)
	pending := st.BuildPending
	pull := [][]string{
		{"git", "-C", dir, "fetch", "origin", branch},
		{"git", "-C", dir, "checkout", branch},
		{"git", "-C", dir, "pull"},
	}
	for i, step := range pull {
		if i == 1 {
			in.setBuildPending(st, true)
		}
		if err := in.runBuild(ctx, builder, dir, step...); err != nil {
			return false, fmt.Errorf("git %s: %w", step[3], err)
		}
		if i == 1 && a.Channel != st.Answers.Channel {
			in.channelSwitched(st, a.Channel)
		}
	}
	after := in.gitHead(ctx, builder, dir)
	if !in.Force && !pending && before != "" && before == after {
		in.setBuildPending(st, false)
		in.UI.OK("Traefik Manager is already up to date, nothing to rebuild")
		in.UI.Info("run tm update --force to reinstall the dependencies and rebuild the assets anyway")
		return false, nil
	}
	if err := in.runBuild(ctx, builder, dir, filepath.Join(dir, "venv", "bin", "pip"), "install", "-q", "--no-cache-dir", "-r", filepath.Join(dir, "requirements.txt"), "gunicorn"); err != nil {
		return false, fmt.Errorf("install python dependencies: %w", err)
	}
	if err := in.runBuild(ctx, builder, dir, "bash", filepath.Join(dir, "scripts", "setup-assets.sh")); err != nil {
		return false, fmt.Errorf("build assets: %w", err)
	}
	if err := systemctl(ctx, "restart", nativeUnit); err != nil {
		return false, err
	}
	in.setBuildPending(st, false)
	in.UI.OK("Traefik Manager updated and restarted")
	return true, nil
}

func (in *Installer) noteBuildPending(st *state.State) {
	if st.BuildPending && st.Mode.IsSystemd() {
		in.UI.Warn("the last Traefik Manager update stopped before its build finished: tm update builds and restarts it")
	}
}

func (in *Installer) setBuildPending(st *state.State, pending bool) {
	if st.BuildPending == pending {
		return
	}
	st.BuildPending = pending
	if err := st.Save(); err != nil {
		in.UI.Warn("could not save tm state: " + err.Error())
	}
}

func (in *Installer) gitHead(ctx context.Context, builder, dir string) string {
	out, err := outputCmd(buildCmd(ctx, builder, dir, "git", "-C", dir, "rev-parse", "HEAD"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
