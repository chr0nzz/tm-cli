package answers

import (
	"strings"
	"testing"
)

func crowdSecConnect(t *testing.T, mode Mode) *Answers {
	t.Helper()
	a := Defaults(mode)
	if a.Dir == "" {
		a.Dir = "/opt/traefik-manager"
	}
	a.Hosts.Manager = "manager.example.test"
	a.TLS = TLS{Method: TLSNone}
	a.CrowdSec.Mode = CrowdSecConnect
	a.CrowdSec.LAPIURL = "http://10.0.0.5:8080"
	a.CrowdSec.MachineID = "tm-box"
	a.SetSecret(SecretCrowdSecAPIKey, "k")
	a.SetSecret(SecretCrowdSecMachinePassword, "p")
	a.Finalize()
	if err := a.Validate(); err != nil {
		t.Fatalf("%s: %v", mode, err)
	}
	return a
}

func TestCrowdSecValuesRefuseInjection(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(a *Answers)
		field string
	}{
		{"compose key in lapi_url", func(a *Answers) { a.CrowdSec.LAPIURL = "http://127.0.0.1:8080\n    privileged: true" }, "crowdsec.lapi_url"},
		{"carriage return in lapi_url", func(a *Answers) { a.CrowdSec.LAPIURL = "http://127.0.0.1:8080\r" }, "crowdsec.lapi_url"},
		{"space in lapi_url", func(a *Answers) { a.CrowdSec.LAPIURL = "http://127.0.0.1:8080 x" }, "crowdsec.lapi_url"},
		{"quote in lapi_url", func(a *Answers) { a.CrowdSec.LAPIURL = "http://127.0.0.1:8080\"" }, "crowdsec.lapi_url"},
		{"variable in lapi_url", func(a *Answers) { a.CrowdSec.LAPIURL = "http://${HOST}:8080" }, "crowdsec.lapi_url"},
		{"specifier in lapi_url", func(a *Answers) { a.CrowdSec.LAPIURL = "http://%H:8080" }, "crowdsec.lapi_url"},
		{"other scheme", func(a *Answers) { a.CrowdSec.LAPIURL = "ftp://10.0.0.5:8080" }, "crowdsec.lapi_url"},
		{"no host", func(a *Answers) { a.CrowdSec.LAPIURL = "http://:8080" }, "crowdsec.lapi_url"},
		{"not a url", func(a *Answers) { a.CrowdSec.LAPIURL = "crowdsec:8080" }, "crowdsec.lapi_url"},
		{"credentials", func(a *Answers) { a.CrowdSec.LAPIURL = "http://u:p@10.0.0.5:8080" }, "crowdsec.lapi_url"},
		{"query", func(a *Answers) { a.CrowdSec.LAPIURL = "http://10.0.0.5:8080/?a=b" }, "crowdsec.lapi_url"},
		{"bad port", func(a *Answers) { a.CrowdSec.LAPIURL = "http://10.0.0.5:99999" }, "crowdsec.lapi_url"},
		{"empty port", func(a *Answers) { a.CrowdSec.LAPIURL = "http://10.0.0.5:" }, "crowdsec.lapi_url"},
		{"empty port with a path", func(a *Answers) { a.CrowdSec.LAPIURL = "http://lapi.example.test:/x" }, "crowdsec.lapi_url"},
		{"empty port on IPv6", func(a *Answers) { a.CrowdSec.LAPIURL = "http://[::1]:" }, "crowdsec.lapi_url"},
		{"compose key in machine_id", func(a *Answers) { a.CrowdSec.MachineID = "tm\n    privileged: true" }, "crowdsec.machine_id"},
		{"space in machine_id", func(a *Answers) { a.CrowdSec.MachineID = "tm box" }, "crowdsec.machine_id"},
		{"quote in machine_id", func(a *Answers) { a.CrowdSec.MachineID = "tm\"" }, "crowdsec.machine_id"},
		{"variable in machine_id", func(a *Answers) { a.CrowdSec.MachineID = "tm$HOME" }, "crowdsec.machine_id"},
		{"dash first in machine_id", func(a *Answers) { a.CrowdSec.MachineID = "-tm" }, "crowdsec.machine_id"},
		{"long machine_id", func(a *Answers) { a.CrowdSec.MachineID = strings.Repeat("a", 65) }, "crowdsec.machine_id"},
	}
	for _, mode := range []Mode{ModeTMDocker, ModeTMNative, ModeFullNative} {
		for _, c := range cases {
			a := crowdSecConnect(t, mode)
			c.edit(a)
			err := a.Validate()
			if err == nil || !strings.Contains(err.Error(), c.field) {
				t.Errorf("%s %s: got %v, want an error about %s", mode, c.name, err, c.field)
			}
		}
	}
}

func TestCrowdSecValuesFromAnswersFile(t *testing.T) {
	a, err := Parse([]byte("mode: tm-docker\ndir: /opt/traefik-manager\nhosts: {manager: manager.example.test}\ncrowdsec:\n  mode: connect\n  lapi_url: \"http://127.0.0.1:8080\\n    privileged: true\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	a.SetSecret(SecretCrowdSecAPIKey, "k")
	a.Finalize()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "crowdsec.lapi_url") {
		t.Fatalf("got %v", err)
	}
}

func TestCrowdSecValuesAccepted(t *testing.T) {
	urls := []string{"http://crowdsec:8080", "http://127.0.0.1:8081/", "https://lapi.example.test", "https://lapi.example.test:8443/base", "http://[::1]:8080"}
	ids := []string{"traefik-manager", "tm-box", "Host_1.lan", strings.Repeat("a", 64), "0123456789abcdef0123456789abcdefRANDOM0123456789"}
	for _, u := range urls {
		for _, id := range ids {
			a := crowdSecConnect(t, ModeTMDocker)
			a.CrowdSec.LAPIURL, a.CrowdSec.MachineID = u, id
			if err := a.Validate(); err != nil {
				t.Errorf("%s %s: %v", u, id, err)
			}
		}
	}
}
