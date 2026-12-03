package installer

import (
	"context"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/state"
)

func customImageReport(st *state.State, images map[string]string) (ComponentReport, bool) {
	a := &st.Answers
	if !a.Images.Custom() {
		return ComponentReport{}, false
	}
	name := "Traefik Manager"
	if st.Mode.IsAgent() {
		name = "Agent"
	}
	installed := a.AppImageRef()
	if _, img := composeService(images, appName(st)); img != "" {
		installed = img
	}
	return ComponentReport{Name: name, Installed: installed, Note: "custom image, not the public release, tm update pulls " + a.AppImageRef() + " again"}, true
}

func imageSourceChanged(prev, next *answers.Answers) bool {
	return prev.AppImageRef() != next.AppImageRef()
}

func (in *Installer) pullApp(ctx context.Context, st *state.State) error {
	svc, _ := composeService(in.composeImages(st), appName(st))
	if svc == "" {
		return nil
	}
	in.UI.Step("Pulling " + st.Answers.AppImageRef())
	return in.compose(ctx, st.Dir, "pull", svc)
}

func (c ImageChange) apply(a *answers.Answers) {
	if c.Channel != "" {
		a.Channel = c.Channel
	}
	if c.Registry != nil {
		a.Images.Registry = *c.Registry
	}
	if c.Tag != nil {
		a.Images.Tag = *c.Tag
	}
}
