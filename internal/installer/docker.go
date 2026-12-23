package installer

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
)

func (in *Installer) installDocker(ctx context.Context, a *answers.Answers, out *render.Output, st *state.State) error {
	in.UI.Step("Creating directory structure at " + a.Dir)
	if err := prepareDockerDir(ctx, a.Dir); err != nil {
		return err
	}
	var created []string
	if a.NativeTraefik() {
		var err error
		if created, err = in.prepareNativeTraefik(ctx, a); err != nil {
			return err
		}
	}
	if err := in.writeOutput(a, out, st, nil); err != nil {
		return err
	}
	if a.NativeTraefik() {
		if err := in.ownCreated(ctx, created); err != nil {
			return err
		}
		if err := in.enableRestartWatcher(ctx, a); err != nil {
			return err
		}
		_, _ = in.setTrustedProxies(ctx, a, st, proxiesInstall)
	}
	in.UI.Step("Pulling images")
	if err := in.compose(ctx, a.Dir, "pull"); err != nil {
		return err
	}
	if composeTM(a.Mode) && !a.NativeTraefik() {
		in.createThenTrust(ctx, a, st)
	}
	in.UI.Step("Starting services")
	if err := in.compose(ctx, a.Dir, "up", "-d"); err != nil {
		return err
	}
	in.UI.OK("Services started")
	if a.NativeTraefik() {
		in.recordNativeComponents(st)
	}
	if a.Mode == answers.ModeFull && a.CrowdSec.Mode == answers.CrowdSecInstall && a.CrowdSec.MachineID != "" {
		in.registerCrowdSecMachine(ctx, a.CrowdSec.MachineID, a.Secrets[answers.SecretCrowdSecMachinePassword])
	}
	if a.Mode == answers.ModeFull || a.Mode == answers.ModeTMDocker {
		in.TempPassword = in.fetchPasswordDocker(ctx)
	}
	return nil
}

func (in *Installer) PrepareDir(ctx context.Context, a *answers.Answers) error {
	if !a.Mode.IsDocker() {
		return nil
	}
	return prepareDockerDir(ctx, a.Dir)
}

func prepareDockerDir(ctx context.Context, dir string) error {
	if host.IsRoot() || !host.NeedsPrivilege(dir) {
		return nil
	}
	if host.Exists(dir) {
		return fmt.Errorf("%s already exists and %s cannot write to it: choose a directory that does not exist yet, or run tm as the user that owns it", dir, host.CurrentUser())
	}
	return ensureOwned(ctx, dir, host.CurrentUser())
}

var composeOverrideNames = []string{"compose.override.yml", "compose.override.yaml", "docker-compose.override.yml", "docker-compose.override.yaml"}

func composeOverride(dir string) (string, error) {
	main := filepath.Join(dir, "docker-compose.yml")
	for _, name := range composeOverrideNames {
		p := filepath.Join(dir, name)
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		if err := host.CheckTrustedLike(p, main); err != nil {
			return "", fmt.Errorf("%w, so tm does not run docker compose with it: fix its owner and permissions, or remove it", err)
		}
		return p, nil
	}
	return "", nil
}

func (in *Installer) composeCmd(ctx context.Context, dir string, args ...string) *exec.Cmd {
	full := append([]string{}, in.Compose[1:]...)
	full = append(full, "-f", filepath.Join(dir, "docker-compose.yml"))
	override, err := composeOverride(dir)
	if override != "" {
		full = append(full, "-f", override)
	}
	full = append(full, args...)
	cmd := host.Command(ctx, in.Compose[0], full...)
	cmd.Dir = dir
	cmd.Env = environWithout(os.Environ(), trustedProxiesKey)
	if err != nil {
		cmd.Err = err
	}
	return cmd
}

func environWithout(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k == key {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (in *Installer) composeQuery(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := in.composeCmd(ctx, dir, args...)
	if len(cmd.Args) > 0 && cmd.Args[0] == "sudo" {
		cmd.Args = append([]string{"sudo", "-n"}, cmd.Args[1:]...)
	}
	return cmd
}

func (in *Installer) compose(ctx context.Context, dir string, args ...string) error {
	return host.Run(in.composeCmd(ctx, dir, args...))
}

func (in *Installer) composeOutput(ctx context.Context, dir string, args ...string) (string, error) {
	return host.Output(in.composeCmd(ctx, dir, args...))
}

func (in *Installer) ensureCompose() error {
	if len(in.Compose) > 0 {
		return nil
	}
	cmd, err := host.ComposeCommand()
	if err != nil {
		return err
	}
	in.Compose = cmd
	return nil
}

func (in *Installer) resolveCompose(st *state.State) error {
	if len(in.Compose) > 0 || st.ComposeCmd == "" {
		return in.ensureCompose()
	}
	if cmd, ok := host.KnownComposeCommand(st.ComposeCmd); ok {
		in.Compose = cmd
		return nil
	}
	if err := in.ensureCompose(); err != nil {
		return err
	}
	detected := strings.Join(in.Compose, " ")
	in.UI.Warn(fmt.Sprintf("compose_cmd %q in %s is not a compose command tm supports, using %s", st.ComposeCmd, st.Path, detected))
	st.ComposeCmd = detected
	return nil
}

func (in *Installer) registerCrowdSecMachine(ctx context.Context, id, password string) {
	in.UI.Step("Registering CrowdSec machine for alerts")
	for i := 0; i < 30; i++ {
		if _, err := host.Output(host.DockerCommand(ctx, "exec", "crowdsec", "cscli", "lapi", "status")); err == nil {
			break
		}
		if !sleep(ctx, 2*time.Second) {
			return
		}
	}
	if _, err := host.Output(host.DockerCommand(ctx, "exec", "crowdsec", "cscli", "machines", "add", id, "--password", password, "--force")); err == nil {
		in.UI.OK(fmt.Sprintf("CrowdSec machine '%s' registered (enables the Alerts view)", id))
		return
	}
	in.UI.Warn("Could not auto-register the CrowdSec machine. Run manually once CrowdSec is up:")
	in.UI.Code(fmt.Sprintf("docker exec crowdsec cscli machines add %s --password '%s' --force", id, password))
}

var passwordRe = regexp.MustCompile(`AUTO-GENERATED[\s\S]{0,400}?Password:\s*(\S+)`)

func (in *Installer) fetchPasswordDocker(ctx context.Context) string {
	in.UI.Step("Waiting for Traefik Manager to generate temporary password")
	for i := 0; i < 20; i++ {
		logs, _ := host.Output(host.DockerCommand(ctx, "logs", "traefik-manager"))
		if m := passwordRe.FindStringSubmatch(logs); m != nil {
			in.UI.OK("Temporary password retrieved")
			return m[1]
		}
		if !sleep(ctx, 1500*time.Millisecond) {
			break
		}
	}
	in.UI.Warn("Could not retrieve temporary password. Check: docker logs traefik-manager")
	return ""
}

func (in *Installer) fetchPasswordNative(ctx context.Context) string {
	in.UI.Step("Waiting for Traefik Manager to generate temporary password")
	for i := 0; i < 20; i++ {
		logs, _ := host.Journalctl(ctx, "traefik-manager", 50)
		if m := passwordRe.FindStringSubmatch(logs); m != nil {
			in.UI.OK("Temporary password retrieved")
			return m[1]
		}
		if !sleep(ctx, 1500*time.Millisecond) {
			break
		}
	}
	in.UI.Warn("Could not retrieve temporary password. Check: sudo journalctl -u traefik-manager")
	return ""
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func containerStatus(ctx context.Context, name string) (status, image string) {
	out, err := host.Output(host.DockerCommand(ctx, "inspect", "--format", "{{.State.Status}} {{.Config.Image}}", name))
	if err != nil {
		return "absent", ""
	}
	parts := strings.SplitN(strings.TrimSpace(out), " ", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return parts[0], ""
}

func serviceNames(a *answers.Answers) []string {
	var names []string
	switch a.Mode {
	case answers.ModeFull:
		names = []string{"traefik", "traefik-manager"}
	case answers.ModeTMDocker:
		names = []string{"traefik-manager"}
	case answers.ModeAgentDocker:
		names = []string{"traefik-manager-agent"}
	case answers.ModeAgentDockerTraefik:
		names = []string{"traefik", "traefik-manager-agent"}
	}
	if a.Restart.Method == answers.RestartProxy && (a.Mode == answers.ModeAgentDockerTraefik || (!a.Mode.IsAgent() && a.UsesRestart())) {
		names = append(names, "socket-proxy")
	}
	if a.CrowdSec.Mode == answers.CrowdSecInstall {
		names = append(names, "crowdsec")
	}
	return names
}
