package host

import (
	"strings"
	"testing"
)

func TestKnownComposeCommand(t *testing.T) {
	orig := geteuid
	t.Cleanup(func() { geteuid = orig })
	cases := []struct {
		stored, user, root string
	}{
		{"docker compose", "docker compose", "docker compose"},
		{"docker-compose", "docker-compose", "docker-compose"},
		{"sudo docker compose", "sudo docker compose", "docker compose"},
		{"sudo docker-compose", "sudo docker-compose", "docker-compose"},
		{"  docker   compose ", "docker compose", "docker compose"},
	}
	for _, c := range cases {
		geteuid = func() int { return 1000 }
		if got, ok := KnownComposeCommand(c.stored); !ok || strings.Join(got, " ") != c.user {
			t.Errorf("user %q = %v %v", c.stored, got, ok)
		}
		geteuid = func() int { return 0 }
		if got, ok := KnownComposeCommand(c.stored); !ok || strings.Join(got, " ") != c.root {
			t.Errorf("root %q = %v %v", c.stored, got, ok)
		}
	}
	for _, bad := range []string{"", "podman compose", "/tmp/docker compose", "./docker-compose", "docker compose -f x", "sh -c x", "sudo -E docker compose", "sudo sudo docker compose"} {
		if got, ok := KnownComposeCommand(bad); ok {
			t.Errorf("%q must not be accepted, got %v", bad, got)
		}
	}
}
