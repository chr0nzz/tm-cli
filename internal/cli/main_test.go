package cli

import (
	"os"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/testguard"
)

func TestMain(m *testing.M) {
	adoptDocker = func() {}
	os.Exit(testguard.Run(m))
}
