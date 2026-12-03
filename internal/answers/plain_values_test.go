package answers

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func proxyAgent() *Answers {
	a := Defaults(ModeAgentDocker)
	a.Restart.Method = RestartProxy
	a.Finalize()
	return a
}

func TestDockerHostAcceptsRealValues(t *testing.T) {
	for _, v := range []string{
		DefaultSocketProxyHost,
		"tcp://127.0.0.1:2375",
		"tcp://docker-proxy.lan:2376",
		"tcp://[::1]:2375",
		"tcp://[fd00::5]:65535",
		"tcp://socket_proxy:2375",
		"tcp://my_proxy.lan_x:2375",
	} {
		a := proxyAgent()
		a.Restart.DockerHost = v
		if err := a.Validate(); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
	for _, m := range []Mode{ModeFull, ModeFullNative, ModeTMDocker, ModeTMNative, ModeAgentDocker, ModeAgentBinary, ModeAgentDockerTraefik} {
		if err := ValidDockerHost(Defaults(m).Restart.DockerHost); err != nil {
			t.Errorf("default for %s: %v", m, err)
		}
	}
}

func TestDockerHostRefusesInjection(t *testing.T) {
	for _, v := range []string{
		"tcp://x:2375\nExecStartPre=/bin/id",
		"tcp://x:2375\r\nExecStartPre=/bin/id",
		"tcp://x:2375 ExecStartPre=/bin/id",
		"tcp://x:2375 #",
		"tcp://x:2375 # c",
		"tcp://${HOME}:2375",
		"tcp://x:${PORT}",
		"tcp://x:2375\n      privileged: true",
		"tcp://x:0",
		"tcp://x:65536",
		"tcp://x",
		"tcp://x:2375/path",
		"tcp://[1.2.3.4]:2375",
		"tcp://[zz]:2375",
		"tcp://my host:2375",
		"http://x:2375",
		"ssh://user@x",
		"unix://var/run/docker.sock",
		"unix:///var/run/../../etc/shadow",
		"unix:///var/run/./docker.sock",
		"unix:///var/run/docker sock",
		"unix:///var/run/$sock",
		"unix:///var/run/",
		"x",
	} {
		a := proxyAgent()
		a.Restart.DockerHost = v
		if err := a.Validate(); err == nil {
			t.Errorf("expected %q to be refused", v)
		}
	}
}

func TestDockerHostCheckedForEveryMethod(t *testing.T) {
	a := proxyAgent()
	a.Restart.Method = RestartSocket
	a.Restart.DockerHost = "tcp://x:2375\nExecStartPre=/bin/id"
	if err := a.Validate(); err == nil {
		t.Fatal("a set docker_host must be checked even when another restart method is chosen")
	}
}

func tlsDocker(email string) *Answers {
	a := Defaults(ModeTMDocker)
	a.Dir = "/srv/tm"
	a.Hosts.Manager = "tm.example.com"
	a.TLS = TLS{Method: TLSHTTP, Email: email}
	a.Finalize()
	return a
}

func TestEmailAcceptedValuesStayPlainYAML(t *testing.T) {
	for _, e := range []string{
		"me@example.com",
		"first.last+tls@sub.example.co.uk",
		"ops_team@example.io",
		"a-b%c@xn--bcher-kva.example",
		"1admin@example.com",
	} {
		if err := tlsDocker(e).Validate(); err != nil {
			t.Errorf("%q: %v", e, err)
			continue
		}
		var got map[string]string
		if err := yaml.Unmarshal([]byte("email: "+e+"\n"), &got); err != nil || got["email"] != e {
			t.Errorf("%q does not read back as a plain YAML string: %v %q", e, err, got["email"])
		}
	}
}

func TestEmailRefusesYAMLSyntax(t *testing.T) {
	for _, e := range []string{
		"{a: b}@example.com",
		"[a]@example.com",
		"*anchor@example.com",
		"&anchor@example.com",
		"!tag@example.com",
		"|me@example.com",
		">me@example.com",
		"'me'@example.com",
		"\"me\"@example.com",
		"%me@example.com",
		"@me@example.com",
		"`me`@example.com",
		"me@example.com #x",
		"me@example.com storage: /etc/passwd",
		"me@exa{mple}.com",
		"me@example.com:",
		"me@example",
		"me@-example.com",
		"me@${HOME}.com",
	} {
		if err := tlsDocker(e).Validate(); err == nil {
			t.Errorf("expected %q to be refused", e)
		}
	}
}

func nativeFull() *Answers {
	a := Defaults(ModeFullNative)
	a.Domain = "example.com"
	a.TLS.Email = "me@example.com"
	return a
}

func TestPathsRefuseCommentsAndInterpolation(t *testing.T) {
	bad := []string{"/etc/traefik #x", "/etc/traefik/${HOME}", "/etc/traefik:", "/etc/traefik/dyn.yml #", "/etc/traefik\t#x"}
	for _, v := range bad {
		a := nativeFull()
		a.Config.Layout = LayoutSingle
		a.Finalize()
		a.Config.Path = v
		if err := a.Validate(); err == nil {
			t.Errorf("config.path %q must be refused", v)
		}
		b := nativeFull()
		b.Config.Layout = LayoutDirectory
		b.Finalize()
		b.Config.Dir = v
		if err := b.Validate(); err == nil {
			t.Errorf("config.dir %q must be refused", v)
		}
		c := Defaults(ModeTMNative)
		c.Config.Layout = LayoutDirectory
		c.Config.Dir = v
		c.Finalize()
		if err := c.Validate(); err == nil {
			t.Errorf("tm-native config.dir %q must be refused", v)
		}
	}
	for _, v := range []string{"/etc/traefik/dynamic", "/etc/traefik/my#dir", "/srv/traefik conf/dyn"} {
		a := Defaults(ModeTMNative)
		a.Config.Layout = LayoutDirectory
		a.Config.Dir = v
		a.Finalize()
		if err := a.Validate(); err != nil {
			t.Errorf("config.dir %q: %v", v, err)
		}
	}
}

func TestDNSVarsRefuseCommentsAndInterpolation(t *testing.T) {
	for _, v := range []string{"value #x", "${HOME}", "$HOME", "pre$IFS", "value:", "trailing "} {
		a := Defaults(ModeFull)
		a.Domain = "example.com"
		a.TLS = TLS{Method: TLSDNS, Email: "me@example.com", Provider: DNSProviderOther, LegoProvider: "exampledns", Vars: map[string]string{"EXAMPLE_REGION": v}}
		a.Finalize()
		err := a.Validate()
		if err == nil || !strings.Contains(err.Error(), "EXAMPLE_REGION") {
			t.Errorf("tls.vars value %q must be refused, got %v", v, err)
		}
	}
	for _, v := range []string{"eu-west-1", "https://api.example.com/v1", "a#b"} {
		a := Defaults(ModeFull)
		a.Domain = "example.com"
		a.TLS = TLS{Method: TLSDNS, Email: "me@example.com", Provider: DNSProviderOther, LegoProvider: "exampledns", Vars: map[string]string{"EXAMPLE_REGION": v}}
		a.Finalize()
		if err := a.Validate(); err != nil {
			t.Errorf("tls.vars value %q: %v", v, err)
		}
	}
}

func TestDockerHostRefusesUnixSocket(t *testing.T) {
	for _, v := range []string{"unix:///var/run/docker.sock", "unix:///run/user/1000/docker.sock"} {
		a := proxyAgent()
		a.Restart.DockerHost = v
		err := a.Validate()
		if err == nil || !strings.Contains(err.Error(), "use restart.method: socket for the local Docker socket") {
			t.Errorf("%q: err = %v", v, err)
		}
	}
}

func TestDockerHostUnderscoreEdges(t *testing.T) {
	for _, v := range []string{"tcp://_:2375", "tcp://socket_proxy_:2375", "tcp://a_b:2375"} {
		if err := ValidDockerHost(v); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
	for _, v := range []string{"tcp://-x:2375", "tcp://x-:2375", "tcp://.x:2375", "tcp://x$y:2375"} {
		if err := ValidDockerHost(v); err == nil {
			t.Errorf("expected %q to be refused", v)
		}
	}
}

func TestPathsRefuseDollar(t *testing.T) {
	for _, v := range []string{"/opt/$HOME/tm", "/opt/tm$x", "/opt/$1", "/opt/$$x", "/opt/tm$", "/opt/$data"} {
		a := Defaults(ModeTMDocker)
		a.Access.ViaTraefik = false
		a.Dir = v
		a.Finalize()
		if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "dir cannot contain $") {
			t.Errorf("%q: err = %v", v, err)
		}
		n := Defaults(ModeTMNative)
		n.Config.Layout = LayoutDirectory
		n.Config.Dir = v
		n.Finalize()
		if err := n.Validate(); err == nil || !strings.Contains(err.Error(), "config.dir cannot contain $") {
			t.Errorf("tm-native %q: err = %v", v, err)
		}
	}
	a := Defaults(ModeTMDocker)
	a.Access.ViaTraefik = false
	a.Dir = "/opt/traefik-manager"
	a.Finalize()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
}
