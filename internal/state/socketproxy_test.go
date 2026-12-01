package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindSocketProxy(t *testing.T) {
	for fixture, restartOnly := range map[string]bool{"tm-docker-proxy": false, "full-connect": false, "tm-docker-proxy-restarts": true} {
		data, err := os.ReadFile(filepath.Join("testdata", fixture, "docker-compose.yml"))
		if err != nil {
			t.Fatal(err)
		}
		p, err := FindSocketProxy(data)
		if err != nil || p == nil || p.Service != "socket-proxy" {
			t.Fatalf("%s: %+v %v", fixture, p, err)
		}
		if p.RestartOnly() != restartOnly || p.Containers == restartOnly {
			t.Errorf("%s: %+v", fixture, p)
		}
	}
	if p, err := FindSocketProxy([]byte("services:\n  traefik:\n    image: traefik:v3\n")); err != nil || p != nil {
		t.Fatalf("no proxy expected: %+v %v", p, err)
	}
	for value, want := range map[string]bool{"1": true, "true": true, "0": false, "'0'": false, "false": false, "": false} {
		p, err := FindSocketProxy([]byte("services:\n  dockerproxy:\n    image: ghcr.io/tecnativa/docker-socket-proxy:latest\n    environment:\n      - CONTAINERS=" + value + "\n"))
		if err != nil || p == nil || p.Containers != want {
			t.Errorf("CONTAINERS=%q: %+v %v", value, p, err)
		}
	}
}
