// Command osmia is the single OsmiaDB binary. It runs the server.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jinford/osmiadb/internal/clock"
	"github.com/jinford/osmiadb/internal/config"
	"github.com/jinford/osmiadb/internal/gen/defs/events"
	"github.com/jinford/osmiadb/internal/gen/defs/serverexitcodes"
	"github.com/jinford/osmiadb/internal/logging"
	"github.com/jinford/osmiadb/internal/server"
	"github.com/jinford/osmiadb/internal/testport"
)

// logOutput is where the server writes its log.
var logOutput = os.Stdout

func main() {
	os.Exit(run().Code())
}

// run runs the server, and returns the exit code of the process.
func run() serverexitcodes.Item {
	if err := testport.Start(); err != nil {
		// The test that drives the ports reads this line. It is not a log line.
		if _, werr := fmt.Fprintln(os.Stderr, "osmia: "+err.Error()); werr != nil {
			return serverexitcodes.Code1
		}
		return serverexitcodes.Code2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load(os.Args[1:], os.LookupEnv, os.ReadFile)
	if err != nil {
		return startupFailed(ctx, logging.New(logOutput, slog.LevelInfo), err)
	}
	logger := logging.New(logOutput, cfg.LogLevel)
	err = server.Run(ctx, server.Deps{Config: cfg, Logger: logger, Clock: clock.Real{}})
	code := serverexitcodes.Code0
	if _, ok := errors.AsType[*server.StartupError](err); ok {
		return startupFailed(ctx, logger, err)
	} else if err != nil {
		code = serverexitcodes.Code1
	}
	if logger.Err() != nil {
		code = serverexitcodes.Code1
	}
	return code
}

// startupFailed writes the line that says that the server did not start
// because of err, and returns the exit code for it.
func startupFailed(ctx context.Context, logger *logging.Logger, err error) serverexitcodes.Item {
	_ = err // The event startup_failed has no field for the cause.
	logger.Log(ctx, events.StartupFailed())
	return serverexitcodes.Code2
}
