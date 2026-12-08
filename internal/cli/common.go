package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/installer"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

var allowUnverified bool

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

var adoptDocker = adoptDockerSudo

func adoptDockerSudo() {
	if host.DockerInstalled() && !host.DockerRunning() && !host.InDockerGroup() && !host.IsRoot() && host.DockerRunsWithSudo() {
		host.UseDockerSudo(true)
	}
}

func newInstaller(u *ui.UI, yes bool) *installer.Installer {
	adoptDocker()
	in := installer.New(u, build.Version)
	in.Yes = yes
	in.AllowUnverified = allowUnverified
	in.Confirm = func(prompt string, def bool) (bool, error) {
		if !ui.Interactive() {
			return def, nil
		}
		return confirm(prompt, def)
	}
	return in
}

func confirm(prompt string, def bool) (bool, error) {
	tty, err := ui.OpenTTY()
	if err != nil {
		return def, nil
	}
	v := def
	form := huh.NewForm(huh.NewGroup(
		huh.NewConfirm().Title(prompt).Affirmative("Yes").Negative("No").Value(&v),
	)).WithTheme(ui.Theme()).WithInput(tty).WithOutput(os.Stdout).WithShowHelp(false)
	if err := form.Run(); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return false, installer.ErrAborted
		}
		return false, err
	}
	return v, nil
}

func installLocation(st *state.State) string {
	switch st.Mode {
	case answers.ModeAgentBinary:
		return answers.AgentBinaryPath + " and its systemd unit"
	case answers.ModeTMNative, answers.ModeFullNative:
		if st.Dir != "" {
			return st.Dir
		}
		return st.Answers.Native.InstallDir
	default:
		return st.Dir
	}
}

func resolveState(cmd *cobra.Command, u *ui.UI) (*state.State, error) {
	dir, _ := cmd.Flags().GetString("dir")
	for {
		st, err := state.Resolve(dir)
		var amb *state.AmbiguousError
		if errors.As(err, &amb) {
			if !ui.Interactive() {
				listInstalls(u, amb)
				u.Line("%s", ui.MutedStyle.Render("an install you no longer use can be dropped from this list with tm forget --dir <dir>"))
				return nil, Exit(1)
			}
			picked, again, perr := pickInstall(cmd.Context(), u, amb)
			if perr != nil {
				return nil, handleAbort(perr)
			}
			if again {
				continue
			}
			return picked, nil
		}
		if errors.Is(err, state.ErrNotFound) {
			return nil, fmt.Errorf("%w here: run tm install, or pass --dir <install dir>", state.ErrNotFound)
		}
		return st, err
	}
}

func listInstalls(u *ui.UI, amb *state.AmbiguousError) {
	u.Error("several installs are known, pick one with --dir:")
	for _, c := range amb.Candidates {
		u.Line("%s", ui.MutedStyle.Render(candidateLabel(c)))
	}
}

var serviceActive = host.ServiceActive

func candidateLabel(c state.Candidate) string {
	if c.Err != nil {
		return fmt.Sprintf("%-22s %s (unreadable: %v)", "?", c.Path, c.Err)
	}
	label := fmt.Sprintf("%-22s %s", c.Mode, c.Selector())
	if unit := candidateUnit(c.Mode); unit != "" && !serviceActive(context.Background(), unit) {
		label += " (" + unit + " is not running)"
	}
	return label
}

func candidateUnit(m answers.Mode) string {
	switch m {
	case answers.ModeAgentBinary:
		return "tma"
	case answers.ModeTMNative, answers.ModeFullNative:
		return "traefik-manager"
	}
	return ""
}

var chooseInstall = chooseInstallForm

var confirmForget = confirm

func chooseInstallForm(ctx context.Context, title string, opts []huh.Option[int]) (int, error) {
	tty, err := ui.OpenTTY()
	if err != nil {
		return -1, err
	}
	choice := -1
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[int]().Title(title).Options(opts...).Value(&choice),
	)).WithTheme(ui.Theme()).WithInput(tty).WithOutput(os.Stdout).WithShowHelp(false)
	if ctx == nil {
		ctx = context.Background()
	}
	if err := form.RunWithContext(ctx); err != nil {
		return -1, err
	}
	return choice, nil
}

const (
	choiceForget = -2
	choiceCancel = -1
)

func pickInstall(ctx context.Context, u *ui.UI, amb *state.AmbiguousError) (*state.State, bool, error) {
	u.Warn("several installs are known on this host")
	var opts []huh.Option[int]
	for i, c := range amb.Candidates {
		if c.Err == nil {
			opts = append(opts, huh.NewOption("Use "+candidateLabel(c), i))
		}
	}
	opts = append(opts,
		huh.NewOption("Stop listing an install I no longer use", choiceForget),
		huh.NewOption("Cancel", choiceCancel),
	)
	choice, err := chooseInstall(ctx, "Which install?", opts)
	if err != nil {
		return nil, false, err
	}
	switch {
	case choice >= 0 && choice < len(amb.Candidates):
		st, err := state.Load(amb.Candidates[choice].Path)
		if err == nil {
			u.Line("%s", ui.MutedStyle.Render("next time, skip this question with --dir "+amb.Candidates[choice].Selector()))
		}
		return st, false, err
	case choice == choiceForget:
		return nil, true, forgetOne(ctx, u, amb)
	default:
		return nil, false, Exit(0)
	}
}

func forgetOne(ctx context.Context, u *ui.UI, amb *state.AmbiguousError) error {
	var opts []huh.Option[int]
	for i, c := range amb.Candidates {
		opts = append(opts, huh.NewOption(candidateLabel(c), i))
	}
	opts = append(opts, huh.NewOption("Cancel", choiceCancel))
	choice, err := chooseInstall(ctx, "Which install should tm stop listing? Its files and services stay as they are", opts)
	if err != nil {
		return err
	}
	if choice < 0 || choice >= len(amb.Candidates) {
		return Exit(0)
	}
	c := amb.Candidates[choice]
	ok, err := confirmForget(fmt.Sprintf("Stop listing %s %s?", c.Mode, c.Selector()), false)
	if err != nil {
		return err
	}
	if !ok {
		return Exit(0)
	}
	if err := state.Forget(c.Path); err != nil {
		return err
	}
	u.OK(fmt.Sprintf("tm no longer lists %s. To use it again, pass --dir %s. To remove it, run tm uninstall --dir %s", c.Path, c.Selector(), c.Selector()))
	return nil
}

func init() {
	register(newForgetCmd)
}

func newForgetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "forget [dir]",
		Short: "Stop listing an install, leaving its files and services as they are",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u := ui.New()
			dir, _ := cmd.Flags().GetString("dir")
			if len(args) == 1 {
				if dir != "" && dir != args[0] {
					return errors.New("pass the install directory once, as an argument or with --dir")
				}
				dir = args[0]
			}
			if dir == "" {
				return errors.New("pass the install to forget: tm forget --dir <dir>")
			}
			st, err := state.Resolve(dir)
			if err != nil {
				return err
			}
			if st.Path == "" || !present(st.Path) {
				return fmt.Errorf("%s has no tm state file, so there is nothing to forget", dir)
			}
			if err := state.Forget(st.Path); err != nil {
				return err
			}
			u.OK(fmt.Sprintf("tm no longer lists %s. To use it again, pass --dir %s. To remove it, run tm uninstall --dir %s", st.Path, dir, dir))
			return nil
		},
	}
}

func present(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func lockInstall(st *state.State) (*state.Lock, error) {
	if st.Path != "" {
		return state.LockFor(st.Path)
	}
	a := st.Answers
	if a.Dir == "" {
		a.Dir = st.Dir
	}
	return state.LockFor(state.PathFor(&a))
}

func handleAbort(err error) error {
	if errors.Is(err, huh.ErrUserAborted) || errors.Is(err, installer.ErrAborted) || errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr)
		return Exit(130)
	}
	return err
}
