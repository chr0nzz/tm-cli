package installer

import (
	"context"
	"fmt"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/ghrelease"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
)

const agentUnit = "tma"

func (in *Installer) installAgentBinary(ctx context.Context, a *answers.Answers, out *render.Output, st *state.State) error {
	if err := in.downloadAgentBinary(ctx, ""); err != nil {
		return err
	}
	if err := in.installCrowdSecPackage(ctx, a); err != nil {
		return err
	}
	in.UI.Step("Installing systemd service")
	if err := in.writeOutput(a, out, st, nil); err != nil {
		return err
	}
	in.registerCrowdSecNative(ctx, a)
	in.reloadCrowdSec(ctx, a)
	if err := host.Systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if err := host.Systemctl(ctx, "enable", "--now", agentUnit); err != nil {
		return err
	}
	in.UI.OK("Service enabled and started")
	return nil
}

var (
	downloadAsset           = ghrelease.Download
	downloadAssetUnverified = ghrelease.DownloadAllowUnverified
)

func (in *Installer) downloadAgentBinary(ctx context.Context, version string) error {
	arch, err := host.Arch()
	if err != nil {
		return err
	}
	if version == "" {
		if version, err = latestRelease(ctx, ghrelease.AgentRepo); err != nil {
			return fmt.Errorf("look up the latest agent release: %w", err)
		}
	}
	asset := "tma-linux-" + arch
	in.UI.Step("Downloading TMA binary " + version)
	if in.AllowUnverified {
		verified, err := downloadAssetUnverified(ctx, ghrelease.AgentRepo, version, asset, answers.AgentBinaryPath, 0o755)
		if err != nil {
			return fmt.Errorf("download %s: %w", asset, err)
		}
		in.UI.OK(asset + " installed to " + answers.AgentBinaryPath)
		if !verified {
			in.UI.Warn("that release publishes no SHA256SUMS, so the binary was not checksum-verified")
		}
		return nil
	}
	if err := downloadAsset(ctx, ghrelease.AgentRepo, version, asset, answers.AgentBinaryPath, 0o755); err != nil {
		return fmt.Errorf("download %s: %w (pass --allow-unverified to install it without a checksum)", asset, err)
	}
	in.UI.OK(asset + " installed to " + answers.AgentBinaryPath)
	return nil
}

func (in *Installer) updateAgentBinary(ctx context.Context, st *state.State) (bool, error) {
	latest, err := latestRelease(ctx, ghrelease.AgentRepo)
	if err != nil {
		return false, fmt.Errorf("look up the latest agent release: %w", err)
	}
	installed := in.CheckHealth(ctx, st).Version
	newer, known := ghrelease.Newer(latest, installed)
	switch {
	case in.Force:
	case !known:
		return false, fmt.Errorf("the running agent does not report its version, so tm does not replace it with %s: check tm status, or run tm update app --force to install %s anyway", latest, latest)
	case !newer:
		in.UI.OK("Agent " + installed + " is already the newest release")
		return false, nil
	}
	if err := in.downloadAgentBinary(ctx, latest); err != nil {
		return false, err
	}
	if err := systemctl(ctx, "restart", agentUnit); err != nil {
		return false, err
	}
	in.UI.OK("Agent updated and restarted")
	return true, nil
}
