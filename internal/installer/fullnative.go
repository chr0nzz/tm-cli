package installer

import (
	"context"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/ghrelease"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
)

const traefikUnit = "traefik"

func (in *Installer) installFullNative(ctx context.Context, a *answers.Answers, out *render.Output, st *state.State) error {
	version, err := in.installTraefikBinary(ctx)
	if err != nil {
		return err
	}
	st.TraefikVersion = version
	in.TraefikVersion = version
	in.UI.Step("Installing Traefik Manager")
	builder, err := in.installBuilder(ctx, a)
	if err != nil {
		return err
	}
	if err := in.cloneOrPullNative(ctx, a, builder); err != nil {
		return err
	}
	if err := in.buildNativeVenv(ctx, a.Native.InstallDir, builder); err != nil {
		return err
	}
	if err := in.installCrowdSecPackage(ctx, a); err != nil {
		return err
	}
	if err := in.prepareData(ctx, a, nativeUser); err != nil {
		return err
	}
	if a.UsesRestart() {
		in.prepareSignalDir(ctx, a, nativeUser)
	}
	if err := in.prepareLogDir(ctx); err != nil {
		return err
	}
	if err := in.writeOutput(a, out, st, nil); err != nil {
		return err
	}
	in.registerCrowdSecNative(ctx, a)
	in.reloadCrowdSec(ctx, a)
	if err := ownTraefikDirs(ctx); err != nil {
		return err
	}
	in.UI.OK("Directories owned by " + nativeUser)
	if err := host.Systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if err := host.Systemctl(ctx, "enable", "--now", traefikUnit); err != nil {
		return err
	}
	in.UI.OK("Traefik service enabled and started")
	if a.UsesRestart() {
		if err := host.Systemctl(ctx, "enable", "--now", restartPathUnit); err != nil {
			return err
		}
		in.UI.OK("Traefik restart watcher enabled (" + restartPathUnit + ")")
	}
	if err := host.Systemctl(ctx, "enable", "--now", nativeUnit); err != nil {
		return err
	}
	in.UI.OK("Traefik Manager service enabled and started")
	in.TempPassword = in.fetchPasswordNative(ctx)
	return nil
}

func (in *Installer) prepareLogDir(ctx context.Context) error {
	if err := ensureOwned(ctx, answers.NativeTraefikLogDir, nativeUser); err != nil {
		return err
	}
	return in.runBuild(ctx, nativeUser, "/", "touch", answers.DefaultAccessLogPath)
}

func ownTraefikDirs(ctx context.Context) error {
	for _, dir := range []string{answers.NativeTraefikConfigDir, answers.NativeTraefikStateDir} {
		if err := ownTree(ctx, dir, nativeUser, 0); err != nil {
			return err
		}
	}
	return nil
}

func (in *Installer) installTraefikBinary(ctx context.Context) (string, error) {
	arch, err := host.Arch()
	if err != nil {
		return "", err
	}
	in.UI.Step("Installing Traefik")
	version, err := ghrelease.LatestVersion(ctx, ghrelease.TraefikRepo)
	if err != nil {
		return "", err
	}
	data, err := ghrelease.FetchTraefikBinary(ctx, version, arch)
	if err != nil {
		return "", err
	}
	if err := host.WriteFile(answers.TraefikBinaryPath, data, 0o755); err != nil {
		return "", err
	}
	in.UI.OK("Traefik " + version + " installed to " + answers.TraefikBinaryPath)
	return version, nil
}

func staticDeclaresPlugins(path string) bool {
	data, err := host.ReadFile(path)
	if err != nil {
		return false
	}
	var doc struct {
		Experimental struct {
			Plugins map[string]any `yaml:"plugins"`
		} `yaml:"experimental"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return false
	}
	return len(doc.Experimental.Plugins) > 0
}

var pluginsStorageDir = filepath.Join(answers.NativeTraefikStateDir, "plugins-storage")
