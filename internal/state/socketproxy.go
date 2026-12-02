package state

import "strings"

const imageSocketProxy = "docker-socket-proxy"

type SocketProxy struct {
	Service       string
	AllowRestarts bool
	Containers    bool
}

func (p *SocketProxy) RestartOnly() bool { return p.AllowRestarts && !p.Containers }

func FindSocketProxy(data []byte) (*SocketProxy, error) {
	c, err := parseCompose(data)
	if err != nil {
		return nil, err
	}
	var name string
	for n, s := range c.Services {
		if s == nil {
			continue
		}
		base := imageName(s.Image)
		if base == imageSocketProxy || (base == "socket-proxy" && (n == "socket-proxy" || s.ContainerName == "socket-proxy")) {
			if name == "" || n < name {
				name = n
			}
		}
	}
	if name == "" {
		return nil, nil
	}
	env := c.Services[name].Environment
	return &SocketProxy{Service: name, AllowRestarts: proxyFlag(env, "ALLOW_RESTARTS"), Containers: proxyFlag(env, "CONTAINERS")}, nil
}

func proxyFlag(env kvList, key string) bool {
	v, ok := env.get(key)
	if !ok {
		return false
	}
	switch strings.ToLower(strings.Trim(strings.TrimSpace(v), `"'`)) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}
