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

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/config"
	"github.com/osmiadb/osmia/internal/gen/defs/events"
	"github.com/osmiadb/osmia/internal/gen/defs/serverexitcodes"
	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/logging"
	"github.com/osmiadb/osmia/internal/memlimit"
	"github.com/osmiadb/osmia/internal/server"
	"github.com/osmiadb/osmia/internal/testport"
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
	if _, err := memlimit.Set(os.LookupEnv, os.DirFS("/")); err != nil {
		return startupFailed(ctx, logger, fmt.Errorf("derive the memory limit: %w", err))
	}
	// A failed write of a log line does not change the exit code. The server
	// keeps running when it cannot write a log line, and the logger records
	// the failure.
	halter := halt.New(logger, os.Exit)
	err = server.Run(ctx, server.Deps{Config: cfg, Logger: logger, Clock: clock.Real{}, Halt: halter})
	if _, ok := errors.AsType[*server.StartupError](err); ok {
		return startupFailed(ctx, logger, err)
	} else if err != nil {
		// The server stopped itself through the halter, which writes the
		// line of the reason once. With os.Exit, the process ends there.
		_ = halter.Stop(ctx, err)
		return serverexitcodes.Code1
	}
	return serverexitcodes.Code0
}

// startupFailed writes the line that says that the server did not start
// because of err, and returns the exit code for it.
func startupFailed(ctx context.Context, logger *logging.Logger, err error) serverexitcodes.Item {
	//msgcheck:allow the error of the start names settings and their values, paths, and addresses, which the rule allows, and the errors of the operating system
	logger.Log(ctx, events.StartupFailed(err.Error()))
	return serverexitcodes.Code2
}
