package installer

import (
	"os"
	"testing"

	"github.com/chr0nzz/tm-cli/internal/testguard"
)

func TestMain(m *testing.M) { os.Exit(testguard.Run(m)) }
