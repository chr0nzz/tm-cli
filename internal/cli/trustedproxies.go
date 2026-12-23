package cli

import (
	"errors"
	"io"
	"os"

	"charm.land/huh/v2"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/installer"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

const (
	proxiesTitle       = "Which proxies may tell Traefik Manager the real client IP?"
	proxiesDescription = "TRUSTED_PROXIES is not set. Traefik Manager reads X-Forwarded-* headers only from these addresses.\nOutbound connections (health checks, Traefik API, agents) are not affected."
	proxiesKeepLabel   = "Keep the current behaviour: trust private, link-local and tailnet ranges"
	proxiesCustomLabel = "Enter my own list"
	proxiesIgnoreLabel = "Ignore: leave it unset and do not ask again"
	proxiesInputTitle  = "Trusted proxies"
	proxiesInputHint   = "Comma separated IPs or CIDRs, for example 100.64.0.5,192.168.1.0/24"
)

func proxiesOptions(q installer.ProxiesQuestion) []huh.Option[installer.ProxiesChoice] {
	var opts []huh.Option[installer.ProxiesChoice]
	if q.Detected != "" {
		opts = append(opts, huh.NewOption("Use the detected value: "+q.Detected, installer.ProxiesDetected))
	}
	return append(opts,
		huh.NewOption(proxiesKeepLabel, installer.ProxiesKeep),
		huh.NewOption(proxiesCustomLabel, installer.ProxiesCustom),
		huh.NewOption(proxiesIgnoreLabel, installer.ProxiesIgnore),
	)
}

func validProxies(s string) error {
	_, err := answers.ParseTrustedProxies(s)
	return err
}

func runForm(in io.Reader, out io.Writer, groups ...*huh.Group) error {
	form := huh.NewForm(groups...).WithTheme(ui.Theme()).WithInput(in).WithOutput(out).WithShowHelp(false)
	if err := form.Run(); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return installer.ErrAborted
		}
		return err
	}
	return nil
}

func askProxies(q installer.ProxiesQuestion) (installer.ProxiesChoice, string, error) {
	tty, err := ui.OpenTTY()
	if err != nil {
		return 0, "", err
	}
	return askProxiesWith(tty, os.Stdout, q)
}

func askProxiesWith(in io.Reader, out io.Writer, q installer.ProxiesQuestion) (installer.ProxiesChoice, string, error) {
	choice := installer.ProxiesKeep
	var list string
	sel := huh.NewSelect[installer.ProxiesChoice]().Title(proxiesTitle).Description(proxiesDescription).Options(proxiesOptions(q)...).Value(&choice)
	custom := huh.NewInput().Title(proxiesInputTitle).Description(proxiesInputHint).Value(&list).Validate(validProxies)
	err := runForm(in, out,
		huh.NewGroup(sel),
		huh.NewGroup(custom).WithHideFunc(func() bool { return choice != installer.ProxiesCustom }),
	)
	if err != nil {
		return 0, "", err
	}
	if choice != installer.ProxiesCustom {
		return choice, "", nil
	}
	return choice, list, nil
}
