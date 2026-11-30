package serverexitcodes

import (
	"os"
	"testing"

	"github.com/osmiadb/osmia/internal/leakcheck"
)

func TestMain(m *testing.M) { os.Exit(leakcheck.Run(m)) }
