package installer

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/ghrelease"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
)

const (
	proxyMinVersion = "1.16.0"
	composeName     = "docker-compose.yml"
	versionFile     = "/app/core/env.py"
)

var appVersionRe = regexp.MustCompile(`(?m)^APP_VERSION\s*=\s*["']([^"']+)["']`)

type proxyNotice struct {
	Detail string
	Advice string
}

func supportsRestartOnlyProxy(version string) bool {
	v, ok := ghrelease.ParseVersion(version)
	if !ok || !v.Exact() {
		return false
	}
	least, _ := ghrelease.ParseVersion(proxyMinVersion)
	return ghrelease.CompareVersions(v, least) >= 0
}

func parseAppVersion(text string) string {
	if m := appVersionRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

func runningManagerVersion(ctx context.Context) string {
	out, err := outputCmd(host.DockerCommand(ctx, "exec", tmContainer, "cat", versionFile))
	if err != nil {
		return ""
	}
	return parseAppVersion(out)
}

func imageManagerVersion(ctx context.Context, image string) string {
	out, err := outputCmd(host.DockerCommand(ctx, "image", "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.version"}}`, image))
	if err != nil {
		return ""
	}
	label := strings.TrimSpace(out)
	if v, ok := ghrelease.ParseVersion(label); ok && v.Exact() {
		return label
	}
	out, err = outputCmd(host.DockerCommand(ctx, "run", "--rm", "--network", "none", "--entrypoint", "cat", image, versionFile))
	if err != nil {
		return ""
	}
	return parseAppVersion(out)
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
	version := runningManagerVersion(ctx)
	if proxy.Containers {
		n := &proxyNotice{Detail: "the " + proxy.Service + " service allows more than restarts need"}
		if supportsRestartOnlyProxy(version) {
			n.Advice = proxyAdvice(st)
			return n
		}
		n.Detail += ", and the newer settings need Traefik Manager " + proxyMinVersion + " or newer (running: " + versionOrUnknown(version) + ")"
		n.Advice = "tm update app"
		return n
	}
	if version != "" && !supportsRestartOnlyProxy(version) {
		return &proxyNotice{Detail: "the " + proxy.Service + " settings need Traefik Manager " + proxyMinVersion + " or newer, running " + version + ", so it cannot restart Traefik", Advice: "tm update app"}
	}
	return nil
}

func proxyAdvice(st *state.State) string {
	if st.Mode == answers.ModeAgentDocker {
		return "set ALLOW_RESTARTS=1, POST=1, CONTAINERS=0 and EVENTS=0 on the proxy, unless another service uses it"
	}
	return "tm reconfigure"
}

func versionOrUnknown(v string) string {
	if v == "" {
		return "unknown version"
	}
	return v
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
	if a.Channel != answers.ChannelBeta && supportsRestartOnlyProxy(imageManagerVersion(ctx, image)) {
		return nil
	}
	in.UI.Step("Pulling " + image)
	in.UI.Info("the socket proxy settings need Traefik Manager " + proxyMinVersion + " or newer")
	if err := runCmd(host.DockerCommand(ctx, "pull", image)); err != nil {
		return fmt.Errorf("pull %s: %w", image, err)
	}
	if version := imageManagerVersion(ctx, image); !supportsRestartOnlyProxy(version) {
		return fmt.Errorf("the socket proxy settings need Traefik Manager %s or newer and %s is %s: docker-compose.yml was not changed", proxyMinVersion, image, versionOrUnknown(version))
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
