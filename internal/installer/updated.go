package installer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/host"
	"github.com/chr0nzz/tm-cli/internal/state"
)

var ErrAppDown = errors.New("the update is installed")

var (
	updateTimeout     = 90 * time.Second
	updateSettle      = 30 * time.Second
	updatePoll        = time.Second
	dockerCallTimeout = 20 * time.Second
)

func interrupted(ctx context.Context) error {
	if err := ctx.Err(); errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func appName(st *state.State) string {
	if st.Mode.IsAgent() {
		return "traefik-manager-agent"
	}
	return "traefik-manager"
}

func ownPort(st *state.State) bool {
	return st.Mode != answers.ModeFull && (st.Mode != answers.ModeTMDocker || !st.Answers.Access.ViaTraefik)
}

func (in *Installer) answersDirectly(ctx context.Context, st *state.State) bool {
	return ownPort(st) && in.CheckHealth(ctx, st).OK
}

func (in *Installer) appContainer(ctx context.Context, st *state.State, images map[string]string) (string, error) {
	svc, _ := composeService(images, appName(st))
	if svc == "" {
		return "", errors.New("no " + appName(st) + " service in docker-compose.yml")
	}
	ctx, cancel := context.WithTimeout(ctx, dockerCallTimeout)
	defer cancel()
	out, err := in.composeQuery(ctx, st.Dir, "ps", "-a", "-q", svc).Output()
	return strings.TrimSpace(string(out)), err
}

func (in *Installer) appState(ctx context.Context, st *state.State, container string) (running bool, restarts string, known bool) {
	if st.Mode.IsDocker() {
		args := append([]string{"inspect", "--format", "{{.State.Status}} {{.RestartCount}}"}, strings.Fields(container)...)
		ctx, cancel := context.WithTimeout(ctx, dockerCallTimeout)
		defer cancel()
		out, err := host.DockerQuery(ctx, args...).Output()
		status, count, ok := strings.Cut(strings.TrimSpace(string(out)), " ")
		if err != nil || !ok || strings.Contains(count, "\n") {
			return false, "", false
		}
		return status == "running", count, true
	}
	unit := nativeUnit
	if st.Mode == answers.ModeAgentBinary {
		unit = agentUnit
	}
	out, err := outputCmd(host.Command(ctx, "systemctl", "show", "-p", "ActiveState", "-p", "NRestarts", unit))
	active := ""
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "ActiveState":
			active = v
		case "NRestarts":
			restarts = v
		}
	}
	return active == "active" || active == "reloading", restarts, err == nil && active != ""
}

func (in *Installer) checkUpdated(ctx context.Context, st *state.State, answered bool, container string) error {
	start := time.Now()
	lastDown := start
	seen := ""
	announced := false
	for {
		h := in.CheckHealth(ctx, st)
		if h.OK {
			return nil
		}
		running, restarts, known := in.appState(ctx, st, container)
		if known && (!running || seen != "" && restarts != seen) {
			lastDown = time.Now()
		}
		if known {
			seen = restarts
		}
		steady := time.Since(lastDown) >= updateSettle
		if steady && (!answered || h.Code >= 300 && h.Code < 500) {
			return nil
		}
		if late := time.Since(start) >= updateTimeout; late && !steady {
			return fmt.Errorf("%w, but %s is not running or keeps restarting: check tm logs", ErrAppDown, appName(st))
		} else if late {
			return fmt.Errorf("%w, but %s does not answer (%s): check tm logs", ErrAppDown, appName(st), h.Err)
		}
		if !sleep(ctx, updatePoll) {
			return interrupted(ctx)
		}
		if !announced {
			announced = true
			in.UI.Info("waiting for it to answer")
		}
	}
}
