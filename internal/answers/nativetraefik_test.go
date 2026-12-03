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
