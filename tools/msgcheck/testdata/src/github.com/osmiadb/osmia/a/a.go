package a

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/events"
	"github.com/osmiadb/osmia/internal/logging"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

const prefix = "table "

type size int64

func errorsOfTheServer(name string, n int, err error) {
	_ = dberr.New(1, "the table does not exist")
	_ = dberr.New(1, prefix+"does not exist")
	_ = dberr.New(1, fmt.Sprintf("the value has %d bytes, and the limit is %d", n, size(n)))
	_ = dberr.New(1, name)                                               // want `the message of an error or a log line is a constant`
	_ = dberr.New(1, err.Error())                                        // want `the message of an error or a log line is a constant`
	_ = dberr.New(1, prefix+name)                                        // want `the message of an error or a log line is a constant`
	_ = dberr.New(1, fmt.Sprintf("the table %s", name))                  // want `an argument of an error or a log line is a constant`
	_ = dberr.New(1, fmt.Sprintf(name))                                  // want `the message of an error or a log line is a constant`
	_ = dberr.New(1, fmt.Sprintf("%d %d", []any{n, n}...))               // want `an argument of an error or a log line is a constant`
	_ = dberr.New(1, "x", dberr.Field(2, "table"), dberr.Field(3, name)) // want `an argument of an error or a log line is a constant`
	//msgcheck:allow the name of a table is what errors may hold
	_ = dberr.New(1, "x", dberr.Field(3, name))
	_ = dberr.New(1, name) //msgcheck:allow the name of a table is what errors may hold
	_ = errors.New(name)
	e := dberr.New(1, "x")
	_ = e.Within(fmt.Sprintf("the step %d", n))
	_ = dberr.New(e.Reason(), "x")                  // want `dberr.New with the reason of another \*dberr.Error drops the metadata`
	_ = dberr.New((e.Reason()), "x")                // want `dberr.New with the reason of another \*dberr.Error drops the metadata`
	_ = e.Within(name)                              // want `the message of an error or a log line is a constant`
	_ = e.Within(fmt.Sprintf("the table %s", name)) // want `an argument of an error or a log line is a constant`
	_ = e.Within(name)                              //msgcheck:allow the name of a table is what errors may hold
}

func dataValues(ctx context.Context, l *logging.Logger, v types.Value, p *osmiav1.Value) {
	_ = dberr.New(1, fmt.Sprintf("the value is NULL: %t, of the kind %d, with %d bytes", v.IsNull(), v.Kind(), len(v.AsString())))
	_ = dberr.New(1, fmt.Sprintf("the value %d", v.AsInt64()))             // want `is not the data of a value`
	_ = dberr.New(1, fmt.Sprintf("the value %t", (v.AsBool())))            // want `is not the data of a value`
	_ = dberr.New(1, fmt.Sprintf("the value %d", uint64(v.AsInt64())))     // want `is not the data of a value`
	_ = dberr.New(1, fmt.Sprintf("the parameter %d", p.GetInt64Value()))   // want `is not the data of a value`
	_ = dberr.New(1, fmt.Sprintf("the parameter %g", p.GetFloat64Value())) // want `is not the data of a value`
	l.Debug(ctx, "x", slog.Bool("value", p.GetBoolValue()))                // want `is not the data of a value`
	_ = events.DiskSpaceLow(uint64(v.AsInt64()), 1)                        // want `is not the data of a value`
	_ = dberr.New(1, "x", dberr.Field(2, v.AsString()))                    // want `is not the data of a value`
	//msgcheck:allow the test allows the data of a value
	_ = dberr.New(1, fmt.Sprintf("the value %d", v.AsInt64()))
}

func logLines(ctx context.Context, l *logging.Logger, name string, n uint64, d time.Duration, attrs []slog.Attr) {
	l.Debug(ctx, "request ended", slog.Int("n", int(n)), slog.Duration("took", d), slog.Bool("ok", true), slog.String("kind", "read"))
	l.Debug(ctx, name)                           // want `the message of an error or a log line is a constant`
	l.Debug(ctx, "x", slog.String("name", name)) // want `an argument of an error or a log line is a constant`
	l.Debug(ctx, "x", slog.String(name, "v"))    // want `an attribute of a log line is a call of a function of log/slog with a constant key`
	l.Debug(ctx, "x", slog.Group("g"))           // want `an attribute of a log line is a call of a function of log/slog with a constant key`
	l.Debug(ctx, "x", attrs[0])                  // want `an attribute of a log line is a call of a function of log/slog with a constant key`
	l.Debug(ctx, "x", attrs...)                  // want `an attribute of a log line is a call of a function of log/slog with a constant key`
	logging.Other{}.Debug(ctx, name)
	_ = events.DiskSpaceLow(n, 10)
	_ = events.ServerStarted("v1", name, nil) // want `an argument of an error or a log line is a constant`
	_ = events.Name(name)
	_ = events.DiskSpaceLow(n, 1).Event()
}

func marks(name string) {
	// want +1 `needs the reason after it`
	//msgcheck:allow
	_ = dberr.New(1, name)

	//msgcheck:allow the comment is two lines above the place // want `allows nothing here`

	_ = dberr.New(1, name) // want `the message of an error or a log line is a constant`

	x := 1 //msgcheck:allow the comment is at the end of another line // want `allows nothing here`
	_ = x
}
