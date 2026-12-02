package installer

import (
	"context"
	"fmt"
	"regexp"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
)

const (
	proxyMinVersion = "1.16.0"
	composeName     = "docker-compose.yml"
	markerFile      = "/app/core/docker_api.py"
)

var restartMarker = regexp.MustCompile(`(?m)^def restart\(container\b`)

type proxyNotice struct {
	Detail string
	Advice string
}

func restartSupport(ctx context.Context, cat ...string) (bool, error) {
	out, err := outputCmd(host.DockerCommand(ctx, append(cat, markerFile)...))
	if err == nil {
		return restartMarker.MatchString(out), nil
	}
	_, err = outputCmd(host.DockerCommand(ctx, append(cat, "/app/app.py")...))
	return false, err
}

func managerSupports(ctx context.Context) (bool, error) {
	return restartSupport(ctx, "exec", tmContainer, "cat")
}

func imageSupports(ctx context.Context, image string) (bool, error) {
	return restartSupport(ctx, "run", "--rm", "--pull", "never", "--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--entrypoint", "cat", image)
}

func (in *Installer) proxyNotice(ctx context.Context, st *state.State) *proxyNotice {
	a := &st.Answers
	if !st.Mode.IsDocker() || a.Restart.Method != answers.RestartProxy {
		return nil
	}
	data, err := host.ReadFile(in.composeFile(st))
	if err != nil {
		return nil
	}
	proxy, err := state.FindSocketProxy(data)
	if err != nil || proxy == nil {
		return nil
	}
	if st.Mode.IsAgent() {
		if proxy.Containers {
			return &proxyNotice{Detail: "the " + proxy.Service + " service allows more than restarts need", Advice: proxyAdvice(st)}
		}
		return nil
	}
	if !proxy.Containers && !proxy.AllowRestarts {
		return nil
	}
	supported, err := managerSupports(ctx)
	if proxy.Containers {
		n := &proxyNotice{Detail: "the " + proxy.Service + " service allows more than restarts need"}
		if supported {
			n.Advice = proxyAdvice(st)
			return n
		}
		n.Detail += ", and the newer settings need Traefik Manager " + proxyMinVersion + " or newer"
		n.Advice = "tm update app"
		return n
	}
	if err == nil && !supported {
		return &proxyNotice{Detail: "the " + proxy.Service + " settings need Traefik Manager " + proxyMinVersion + " or newer, so the running one cannot restart Traefik", Advice: "tm update app"}
	}
	return nil
}

func proxyAdvice(st *state.State) string {
	if st.Mode == answers.ModeAgentDocker {
		return "set ALLOW_RESTARTS=1, POST=1, CONTAINERS=0 and EVENTS=0 on the proxy, unless another service uses it"
	}
	return "tm reconfigure"
}

func (in *Installer) warnProxy(ctx context.Context, st *state.State) {
	n := in.proxyNotice(ctx, st)
	if n == nil {
		return
	}
	in.UI.Blank()
	in.UI.Warn("socket proxy: " + n.Detail)
	in.UI.Code(n.Advice)
}

func (in *Installer) ensureProxySupport(ctx context.Context, a *answers.Answers, out *render.Output) error {
	if !a.Mode.IsDocker() || a.Mode.IsAgent() {
		return nil
	}
	rendered := renderedCompose(out)
	proxy, err := state.FindSocketProxy(rendered)
	if err != nil || proxy == nil {
		return err
	}
	images, err := state.ServiceImages(rendered)
	if err != nil {
		return err
	}
	_, image := composeService(images, "traefik-manager")
	if image == "" {
		return nil
	}
	if a.Channel != answers.ChannelBeta {
		if ok, _ := imageSupports(ctx, image); ok {
			return nil
		}
	}
	in.UI.Step("Pulling " + image)
	in.UI.Info("the socket proxy settings need Traefik Manager " + proxyMinVersion + " or newer")
	if err := runCmd(host.DockerCommand(ctx, "pull", image)); err != nil {
		return fmt.Errorf("pull %s: %w", image, err)
	}
	ok, err := imageSupports(ctx, image)
	if err != nil {
		return fmt.Errorf("the socket proxy settings need Traefik Manager %s or newer and %s could not be checked: nothing was changed, check that Docker can run it and try again: %w", proxyMinVersion, image, err)
	}
	if !ok {
		return fmt.Errorf("the socket proxy settings need Traefik Manager %s or newer and %s is older: nothing was changed, update Traefik Manager first or choose another restart method", proxyMinVersion, image)
	}
	return nil
}

func renderedCompose(out *render.Output) []byte {
	for _, f := range out.Files {
		if f.Path == composeName {
			return []byte(f.Content)
		}
	}
	return nil
}
