package answers

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	DefaultRegistry = "ghcr.io/chr0nzz"
	ImagesDefault   = "default"
	managerRepo     = "traefik-manager"
	agentRepo       = "traefik-manager-agent"
	maxRegistryLen  = 200
)

type Images struct {
	Registry string `yaml:"registry,omitempty"`
	Tag      string `yaml:"tag,omitempty"`
}

func (i Images) Custom() bool { return i.Registry != "" || i.Tag != "" }

var (
	registryRe = regexp.MustCompile(`^([a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*)(?::([0-9]{1,5}))?((?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*)$`)
	imageTagRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

func ValidRegistry(s string) error {
	if strings.Contains(s, "://") {
		return fmt.Errorf("image registry %q: give the registry host and path without a scheme, e.g. registry.example.test/team", s)
	}
	m := registryRe.FindStringSubmatch(s)
	if len(s) > maxRegistryLen || m == nil {
		return fmt.Errorf("image registry %q is not a valid registry host and path: use lowercase letters, digits, dots, dashes and an optional :port, e.g. registry.example.test/team", s)
	}
	if m[2] != "" {
		if p, err := strconv.Atoi(m[2]); err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("image registry %q has an invalid port", s)
		}
	}
	return nil
}

func ValidImageTag(s string) error {
	if !imageTagRe.MatchString(s) {
		return fmt.Errorf("image tag %q is not a valid tag: use up to 128 letters, digits, '_', '.' or '-', not starting with '.' or '-'", s)
	}
	return nil
}

func ParseRegistry(s string) (string, error) {
	if s == ImagesDefault {
		return "", nil
	}
	if err := ValidRegistry(s); err != nil {
		return "", err
	}
	if s == DefaultRegistry {
		return "", nil
	}
	return s, nil
}

func ParseImageTag(s string) (string, error) {
	if s == ImagesDefault {
		return "", nil
	}
	if err := ValidImageTag(s); err != nil {
		return "", err
	}
	return s, nil
}

func (a *Answers) ValidateImages() error {
	if a.Images.Registry != "" {
		if err := ValidRegistry(a.Images.Registry); err != nil {
			return err
		}
	}
	if a.Images.Tag != "" {
		if err := ValidImageTag(a.Images.Tag); err != nil {
			return err
		}
	}
	if a.Images.Custom() && !a.Mode.IsDocker() {
		return fmt.Errorf("a custom image registry or tag only applies to Docker installs (full, tm-docker, agent-docker, agent-docker-traefik): %s installs download from GitHub, not from an image", a.Mode)
	}
	return nil
}

func (a *Answers) Registry() string {
	if a.Images.Registry != "" {
		return a.Images.Registry
	}
	return DefaultRegistry
}

func (a *Answers) ManagerImageRef() string {
	return a.Registry() + "/" + managerRepo + ":" + a.ImageTag()
}

func (a *Answers) AgentImageRef() string {
	return a.Registry() + "/" + agentRepo + ":" + a.ImageTag()
}

func (a *Answers) AppImageRef() string {
	if a.Mode.IsAgent() {
		return a.AgentImageRef()
	}
	return a.ManagerImageRef()
}

func (a *Answers) channelTag() string {
	if a.Channel == ChannelBeta {
		return ChannelBeta
	}
	return "latest"
}

func (a *Answers) ImageTag() string {
	if a.Images.Tag != "" {
		return a.Images.Tag
	}
	return a.channelTag()
}

func ImagesFromRef(image string) (Images, bool) {
	if strings.Contains(image, "@") {
		return Images{}, false
	}
	slash := strings.LastIndex(image, "/")
	if slash <= 0 {
		return Images{}, false
	}
	name, tag := image, ""
	if i := strings.LastIndex(image, ":"); i > slash {
		name, tag = image[:i], image[i+1:]
	}
	repo := name[slash+1:]
	if repo != managerRepo && repo != agentRepo {
		return Images{}, false
	}
	registry := name[:slash]
	if registry == DefaultRegistry || ValidRegistry(registry) != nil {
		return Images{}, false
	}
	out := Images{Registry: registry}
	if tag != "" && tag != "latest" && tag != ChannelBeta && ValidImageTag(tag) == nil {
		out.Tag = tag
	}
	return out, true
}
