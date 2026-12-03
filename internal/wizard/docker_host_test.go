package wizard

import (
	"strings"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

func TestDockerHostInput(t *testing.T) {
	for _, v := range []string{answers.DefaultSocketProxyHost, " tcp://10.0.0.2:2375 ", "tcp://socket_proxy:2375"} {
		if err := dockerHost(v); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
	for _, v := range []string{"", "tcp://x:2375\nExecStartPre=/bin/id", "tcp://x:2375 #", "tcp://${HOME}:2375", "unix:///var/run/docker.sock"} {
		if err := dockerHost(v); err == nil {
			t.Errorf("expected %q to be refused", v)
		}
	}
}

func TestDockerHostInputExplainsUnixSocket(t *testing.T) {
	err := dockerHost("unix:///var/run/docker.sock")
	if err == nil || !strings.Contains(err.Error(), "use restart.method: socket for the local Docker socket") {
		t.Fatalf("err = %v", err)
	}
}
