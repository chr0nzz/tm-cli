package cli

import (
	"github.com/spf13/cobra"

	"github.com/chr0nzz/tm-cli/internal/host"
)

func init() { register(newOwnCmd) }

func newOwnCmd() *cobra.Command {
	return &cobra.Command{
		Use:    host.OwnCommand,
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			skipped, err := host.RunOwn(args)
			host.PrintSkipped(skipped)
			return err
		},
	}
}
