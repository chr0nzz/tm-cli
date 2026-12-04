package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/chr0nzz/tm-cli/internal/ghrelease"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

func init() { register(newSelfUpdateCmd) }

var (
	latestTM   = ghrelease.LatestVersion
	downloadTM = ghrelease.Download
)

type selfUpdatePlan struct {
	Target string
	Note   string
}

func planSelfUpdate(ctx context.Context, current, requested string, force bool) (selfUpdatePlan, error) {
	target := ghrelease.NormalizeVersion(requested)
	explicit := target != "latest"
	if !explicit {
		latest, err := latestTM(ctx, ghrelease.Repo)
		if err != nil {
			return selfUpdatePlan{}, fmt.Errorf("look up latest release: %w", err)
		}
		target = latest
	}
	if _, ok := ghrelease.ParseVersion(target); !ok {
		return selfUpdatePlan{}, fmt.Errorf("%q is not a release version", target)
	}
	newer, known := ghrelease.Newer(target, current)
	switch {
	case force:
		return selfUpdatePlan{Target: target}, nil
	case !known:
		return selfUpdatePlan{}, fmt.Errorf("tm %s is a development build, so tm does not replace it with %s: run tm self-update --force to install it anyway", current, target)
	case newer:
		return selfUpdatePlan{Target: target, Note: "latest release is " + target + ", installed is " + current}, nil
	case !explicit:
		return selfUpdatePlan{Note: "tm " + current + " is already the latest release"}, nil
	}
	return selfUpdatePlan{}, fmt.Errorf("tm %s is not newer than the installed %s, so tm does not install it: add --force to install it anyway", target, current)
}

func newSelfUpdateCmd() *cobra.Command {
	var version string
	var force bool
	cmd := &cobra.Command{
		Use:   "self-update",
		Short: "Update tm itself from GitHub releases",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := signalContext()
			defer cancel()
			u := ui.New()
			arch, err := host.Arch()
			if err != nil {
				return err
			}
			plan, err := planSelfUpdate(ctx, build.Version, version, force)
			if err != nil {
				return err
			}
			if plan.Target == "" {
				u.OK(plan.Note)
				return nil
			}
			if plan.Note != "" {
				u.Info(plan.Note)
			}
			exe := host.Executable()
			u.Step("Downloading tm " + plan.Target)
			if err := downloadTM(ctx, ghrelease.Repo, plan.Target, "tm-linux-"+arch, exe, 0o755); err != nil {
				return err
			}
			u.OK("tm updated at " + exe)
			return nil
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "install this release instead of the latest")
	cmd.Flags().BoolVar(&force, "force", false, "install the release even when it is not newer than this tm")
	return cmd
}
