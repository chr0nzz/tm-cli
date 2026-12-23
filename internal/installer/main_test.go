package installer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/testguard"
)

var realNetworkSubnets = networkSubnets

func TestMain(m *testing.M) {
	networkSubnets = func(context.Context, string) (string, error) { return "", errors.New("no docker in tests") }
	missing := filepath.Join(os.TempDir(), "tm-tests-missing")
	tmUnitPath = filepath.Join(missing, "traefik-manager.service")
	tmEnvPath = filepath.Join(missing, "env")
	os.Exit(testguard.Run(m))
}
