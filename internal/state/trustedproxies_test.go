package state

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

func TestServiceNetworks(t *testing.T) {
	head := "networks:\n  traefik-net:\n    external: false\n    name: traefik-net\n  socket-proxy-net:\n    internal: true\n  ext:\n    external: true\n  plain: {}\nservices:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n"
	cases := []struct {
		name, body, want string
		fails            bool
	}{
		{"one network", "    networks:\n      - traefik-net\n", "traefik-net", false},
		{"internal networks are skipped", "    networks:\n      - traefik-net\n      - socket-proxy-net\n", "traefik-net", false},
		{"map form", "    networks:\n      traefik-net:\n        aliases: [tm]\n", "traefik-net", false},
		{"external without a name", "    networks:\n      - ext\n", "ext", false},
		{"two networks", "    networks:\n      - traefik-net\n      - ext\n", "traefik-net,ext", false},
		{"only internal", "    networks:\n      - socket-proxy-net\n", "", false},
		{"no networks", "    ports: [\"5000:5000\"]\n", "", true},
		{"network_mode", "    network_mode: host\n", "", true},
		{"network_mode and networks", "    network_mode: service:x\n    networks:\n      - traefik-net\n", "", true},
		{"undefined network", "    networks:\n      - other\n", "", true},
		{"project scoped name", "    networks:\n      - plain\n", "", true},
	}
	for _, c := range cases {
		got, key, err := ServiceNetworks([]byte(head+c.body), "traefik-manager")
		if c.fails != (err != nil) || strings.Join(got, ",") != c.want || !c.fails && key != "traefik-manager" {
			t.Errorf("%s: got %v, %q, %v", c.name, got, key, err)
		}
	}
	if _, key, err := ServiceNetworks([]byte("networks:\n  n:\n    name: n\nservices:\n  tm:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n    networks: [n]\n"), "traefik-manager"); err != nil || key != "tm" {
		t.Errorf("renamed service: key %q, %v", key, err)
	}
	if _, _, err := ServiceNetworks([]byte("services:\n  traefik:\n    image: traefik\n"), "traefik-manager"); err == nil {
		t.Error("a compose file without traefik-manager is accepted")
	}
}

func TestChangesNetworks(t *testing.T) {
	cases := map[string]bool{
		"services:\n  traefik-manager:\n    environment:\n      - A=1\n":                    false,
		"services:\n  traefik:\n    networks: [x]\n":                                        false,
		"services:\n  traefik-manager:\n    networks:\n      - other\n":                     true,
		"services:\n  traefik-manager:\n    network_mode: host\n":                           true,
		"networks:\n  traefik-net:\n    name: elsewhere\n":                                  true,
		"services:\n  tm:\n    image: ghcr.io/chr0nzz/traefik-manager\n    networks: [x]\n": true,
		"services: [": true,
	}
	for body, want := range cases {
		if got, _ := ChangesNetworks([]byte(body), "traefik-manager", "traefik-manager"); got != want {
			t.Errorf("%q: got %v", body, got)
		}
	}
	keyed := []struct {
		body, key string
		want      bool
	}{
		{"services:\n  tm:\n    networks: [x]\n", "tm", true},
		{"services:\n  tm:\n    network_mode: host\n", "tm", true},
		{"services:\n  tm:\n    environment: [A=1]\n", "tm", false},
		{"services:\n  traefik:\n    networks: [x]\n", "tm", false},
		{"services:\n  traefik:\n    networks: [x]\n", "", true},
		{"services:\n  traefik:\n    network_mode: host\n", "", true},
		{"services:\n  traefik:\n    environment: [A=1]\n", "", false},
	}
	for _, c := range keyed {
		if got, _ := ChangesNetworks([]byte(c.body), "traefik-manager", c.key); got != c.want {
			t.Errorf("%q with key %q: got %v", c.body, c.key, got)
		}
	}
}

func TestTrustedProxiesRecordRoundTrips(t *testing.T) {
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = t.TempDir()
	a.Finalize()
	st := New(a, "test", "docker compose")
	st.TrustedProxies = &TrustedProxies{Value: "172.18.0.0/16", Detected: true}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := Load(filepath.Join(a.Dir, ".tm", "state.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if got.TrustedProxies == nil || *got.TrustedProxies != *st.TrustedProxies {
		t.Fatalf("record is %+v", got.TrustedProxies)
	}
}
