package cli

import (
	"github.com/spf13/cobra"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/installer"
)

type imageFlags struct {
	registry string
	tag      string
}

func addImageFlags(cmd *cobra.Command, f *imageFlags) {
	cmd.Flags().StringVar(&f.registry, "registry", "", "pull the Traefik Manager and agent images from this registry (default goes back to the public one)")
	cmd.Flags().StringVar(&f.tag, "image-tag", "", "use this image tag instead of the channel tag (default goes back to the channel tag)")
	_ = cmd.Flags().MarkHidden("registry")
	_ = cmd.Flags().MarkHidden("image-tag")
}

func imageChange(cmd *cobra.Command, f imageFlags) (installer.ImageChange, error) {
	var c installer.ImageChange
	if cmd.Flags().Changed("registry") {
		r, err := answers.ParseRegistry(f.registry)
		if err != nil {
			return c, err
		}
		c.Registry = &r
	}
	if cmd.Flags().Changed("image-tag") {
		t, err := answers.ParseImageTag(f.tag)
		if err != nil {
			return c, err
		}
		c.Tag = &t
	}
	return c, nil
}

func checkImageMode(c installer.ImageChange, mode answers.Mode) error {
	a := answers.Answers{Mode: mode}
	if c.Registry != nil {
		a.Images.Registry = *c.Registry
	}
	if c.Tag != nil {
		a.Images.Tag = *c.Tag
	}
	return a.ValidateImages()
}
