package answers

import (
	"strings"
	"testing"
)

func nativeTraefik() *Answers {
	a := Defaults(ModeTMDocker)
	a.Dir = "/opt/traefik-manager"
	a.Hosts.Manager = "manager.example.test"
	a.TLS = TLS{Method: TLSNone}
	a.Config = Config{Layout: LayoutDirectory, Dir: "/etc/traefik/dynamic"}
	a.Mounts.StaticConfig = true
	a.Restart = Restart{Method: RestartPoisonPill, TraefikSystemd: true, TraefikService: "traefik", SignalFile: DefaultSignalFile}
	a.Access = Access{Port: "5955"}
	return a
}

func TestNativeTraefikFinalize(t *testing.T) {
	a := nativeTraefik()
	a.Access.ViaTraefik = true
	a.Restart.Method = RestartProxy
	a.Finalize()
	if !a.NativeTraefik() {
		t.Fatal("restart.traefik_systemd must select the native Traefik layout")
	}
	if a.Access.ViaTraefik || a.Access.Port != "5955" {
		t.Fatalf("labels do not apply and the port must stay: %+v", a.Access)
	}
	if a.Restart.Method != RestartPoisonPill || a.Restart.SignalFile != DefaultNativeSignalFile {
		t.Fatalf("restart: %+v", a.Restart)
	}
	if a.ManagerHostPort() != "127.0.0.1:5955" {
		t.Fatal(a.ManagerHostPort())
	}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeTraefikRefusesBadInput(t *testing.T) {
	cases := []struct {
		name string
		edit func(a *Answers)
		want string
	}{
		{"non-loopback bind", func(a *Answers) { a.Access.Port = "0.0.0.0:5955" }, "access.port"},
		{"bind address", func(a *Answers) { a.Access.Port = "192.0.2.1:5955" }, "access.port"},
		{"relative config.dir", func(a *Answers) { a.Config.Dir = "etc/traefik/dynamic" }, "config.dir"},
		{"dotted config.dir", func(a *Answers) { a.Config.Dir = "/etc/traefik/../../root" }, "config.dir"},
		{"home config.dir", func(a *Answers) { a.Config.Dir = "~/dynamic" }, "config.dir"},
		{"colon in config.dir", func(a *Answers) { a.Config.Dir = "/etc/traefik/x:/app" }, "config.dir"},
		{"empty config.dir", func(a *Answers) { a.Config.Dir = "" }, "config.dir"},
		{"root config.dir", func(a *Answers) { a.Config.Dir = "/" }, "config.dir"},
		{"dotted static config", func(a *Answers) { a.Mounts.StaticConfigPath = "/etc/traefik/./traefik.yml" }, "mounts.static_config_path"},
		{"signal file at the root", func(a *Answers) { a.Restart.SignalFile = "/restart.sig" }, "restart.signal_file"},
		{"dotted signal file", func(a *Answers) { a.Restart.SignalFile = "/var/lib/../restart.sig" }, "restart.signal_file"},
		{"api port clash", func(a *Answers) { a.Access.Port = "8080" }, "Traefik API port"},
		{"crowdsec container", func(a *Answers) { a.CrowdSec.Mode = CrowdSecInstall }, "crowdsec.mode install"},
		{"specifier in signal file", func(a *Answers) { a.Restart.SignalFile = "/srv/sig%h/restart.sig" }, "restart.signal_file"},
		{"specifier in config.dir", func(a *Answers) { a.Config.Dir = "/srv/dyn%i" }, "config.dir"},
		{"specifier in static config", func(a *Answers) { a.Mounts.StaticConfigPath = "/etc/traefik/%n.yml" }, "mounts.static_config_path"},
		{"signed port", func(a *Answers) { a.Access.Port = "+5955" }, "access.port"},
		{"leading zero port", func(a *Answers) { a.Access.Port = "05955" }, "access.port"},
		{"zero port", func(a *Answers) { a.Access.Port = "0" }, "access.port"},
		{"port too high", func(a *Answers) { a.Access.Port = "65536" }, "access.port"},
		{"port with space", func(a *Answers) { a.Access.Port = "5955 " }, "access.port"},
		{"timer unit", func(a *Answers) { a.Restart.TraefikService = "traefik.timer" }, "restart.traefik_service"},
		{"target unit", func(a *Answers) { a.Restart.TraefikService = "traefik.target" }, "restart.traefik_service"},
		{"socket unit", func(a *Answers) { a.Restart.TraefikService = "traefik.socket" }, "restart.traefik_service"},
		{"path unit", func(a *Answers) { a.Restart.TraefikService = "traefik-restart.path" }, "restart.traefik_service"},
		{"timer before service", func(a *Answers) { a.Restart.TraefikService = "traefik.timer.service" }, "restart.traefik_service"},
		{"template without instance", func(a *Answers) { a.Restart.TraefikService = "traefik@.service" }, "restart.traefik_service"},
		{"bare template", func(a *Answers) { a.Restart.TraefikService = "traefik@" }, "restart.traefik_service"},
		{"two at signs", func(a *Answers) { a.Restart.TraefikService = "traefik@a@b" }, "restart.traefik_service"},
		{"slash in service", func(a *Answers) { a.Restart.TraefikService = "../traefik" }, "restart.traefik_service"},
		{"space in service", func(a *Answers) { a.Restart.TraefikService = "traefik main" }, "restart.traefik_service"},
		{"quote in service", func(a *Answers) { a.Restart.TraefikService = "traefik\"" }, "restart.traefik_service"},
		{"semicolon in service", func(a *Answers) { a.Restart.TraefikService = "traefik;reboot" }, "restart.traefik_service"},
		{"service too long", func(a *Answers) { a.Restart.TraefikService = "t" + strings.Repeat("x", 250) }, "restart.traefik_service"},
		{"signed api port", func(a *Answers) { a.Network.TraefikAPIPort = "+8080" }, "network.traefik_api_port"},
		{"leading zero api port", func(a *Answers) { a.Network.TraefikAPIPort = "08080" }, "network.traefik_api_port"},
		{"specifier in service", func(a *Answers) { a.Restart.TraefikService = "traefik%i" }, "restart.traefik_service"},
		{"dotted service", func(a *Answers) { a.Restart.TraefikService = "traefik.service.d" }, "restart.traefik_service"},
		{"dash service", func(a *Answers) { a.Restart.TraefikService = "-traefik" }, "restart.traefik_service"},
	}
	for _, c := range cases {
		a := nativeTraefik()
		a.Finalize()
		c.edit(a)
		err := a.Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error about %s", c.name, err, c.want)
		}
	}
}

func TestNativeTraefikMachineFromPassword(t *testing.T) {
	t.Setenv(SecretCrowdSecMachinePassword, "pw")
	a := nativeTraefik()
	a.CrowdSec = CrowdSec{Mode: CrowdSecConnect, LAPIURL: "http://127.0.0.1:8081"}
	a.LoadSecretsFromEnv()
	a.Finalize()
	if a.CrowdSec.MachineID != CrowdSecMachineID || a.Secrets[SecretCrowdSecMachinePassword] != "pw" {
		t.Fatalf("machine credentials not picked up: %+v", a.CrowdSec)
	}
	d := Defaults(ModeTMDocker)
	d.Dir = "/opt/traefik-manager"
	d.CrowdSec = CrowdSec{Mode: CrowdSecConnect, LAPIURL: "http://crowdsec:8080"}
	d.LoadSecretsFromEnv()
	d.Finalize()
	if d.CrowdSec.MachineID != "" {
		t.Fatal("the Docker Traefik layout must keep machine_id from the answers only")
	}
}

func TestDockerTraefikKeepsItsDefaults(t *testing.T) {
	a := Defaults(ModeTMDocker)
	a.Dir = "/opt/traefik-manager"
	a.Hosts.Manager = "manager.example.test"
	a.Config.Dir = "relative/is/ignored"
	a.Mounts.StaticConfig = true
	a.Restart.Method = RestartSocket
	a.Finalize()
	if a.NativeTraefik() || a.Restart.Method != RestartSocket || a.Restart.SignalFile != DefaultSignalFile {
		t.Fatalf("Docker Traefik answers changed: %+v", a.Restart)
	}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeTraefikAcceptsServiceAndPortForms(t *testing.T) {
	for _, svc := range []string{"traefik", "traefik.service", "traefik-v3", "my_traefik.service", "traefik@main", "traefik@main.service", "traefik.v3", "traefik.v3.service", "srv.traefik@edge-1.service"} {
		for _, p := range []string{"1", "5955", "65535"} {
			a := nativeTraefik()
			a.Finalize()
			a.Restart.TraefikService = svc
			a.Access.Port = p
			if err := a.Validate(); err != nil {
				t.Errorf("%s %s: %v", svc, p, err)
			}
		}
	}
}

func TestNativeTraefikMiddlewares(t *testing.T) {
	a := nativeTraefik()
	a.Access.Middlewares = []string{"tailnet-only@file", "secure_headers", "auth-chain@kubernetescrd", "ip"}
	a.Finalize()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a", MaxMiddlewareLength+1)
	many := make([]string, MaxMiddlewares+1)
	for i := range many {
		many[i] = "m" + strings.Repeat("x", i+1)
	}
	for name, list := range map[string][]string{
		"empty":          {""},
		"leading at":     {"@file"},
		"two providers":  {"a@b@c"},
		"empty provider": {"tailnet@"},
		"colon":          {"a:b"},
		"yaml flow":      {"[a]"},
		"yaml map":       {"{a: b}"},
		"comment":        {"a #b"},
		"quote":          {`a"b`},
		"backslash":      {`a\b`},
		"newline":        {"a\nb"},
		"space":          {"a b"},
		"dot":            {"a.b@file"},
		"anchor":         {"&a"},
		"alias":          {"*a"},
		"dash":           {"-a"},
		"unicode":        {"täil@file"},
		"too long":       {long},
		"too many":       many,
		"duplicate":      {"a@file", "a@file"},
	} {
		a := nativeTraefik()
		a.Access.Middlewares = list
		a.Finalize()
		if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "access.middlewares") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	a = nativeTraefik()
	a.Access.Middlewares = []string{"tailnet-only@file"}
	a.Hosts.Manager = ""
	a.Finalize()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "hosts.manager") {
		t.Fatalf("middlewares without a route: %v", err)
	}
	a = nativeTraefik()
	a.Access.Middlewares = []string{"tailnet-only@file"}
	a.Config = Config{Layout: LayoutSingle, Path: "/etc/traefik/dynamic.yml"}
	a.Finalize()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "config.layout directory") {
		t.Fatalf("middlewares with a single file layout: %v", err)
	}
	for _, mode := range []Mode{ModeTMDocker, ModeFull, ModeFullNative, ModeTMNative} {
		a := Defaults(mode)
		a.Dir = "/opt/traefik-manager"
		a.Hosts.Manager = "manager.example.test"
		a.Access.Middlewares = []string{"tailnet-only@file"}
		a.Finalize()
		if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "only used by tm-docker with a native Traefik") {
			t.Errorf("%s: got %v", mode, err)
		}
	}
}

func TestParseMiddlewares(t *testing.T) {
	got := ParseMiddlewares(" tailnet-only@file, secure ,,auth\tchain ")
	if strings.Join(got, "|") != "tailnet-only@file|secure|auth|chain" {
		t.Fatalf("got %q", got)
	}
	if ParseMiddlewares("  , ") != nil {
		t.Fatal("blank input must give no middlewares")
	}
}

func TestCloneCopiesMiddlewares(t *testing.T) {
	a := nativeTraefik()
	a.Access.Middlewares = []string{"a@file"}
	c := a.Clone()
	c.Access.Middlewares[0] = "b@file"
	if a.Access.Middlewares[0] != "a@file" {
		t.Fatal("Clone shares the middlewares slice")
	}
}
