package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	clidefs "github.com/osmiadb/osmia/internal/gen/defs/cli"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

const sqlName = "osmia sql"

// Prompts of the interactive mode. The prompt shows whether a transaction is
// open, and whether the statement goes on.
const (
	promptReady    = "osmia> "
	promptInTx     = "osmia*> "
	promptContinue = "     -> "
)

// runSQL runs osmia sql. With -c or -f, or when the standard input is not a
// terminal, it runs the statements of the text, and stops at the first
// statement that fails. Otherwise it reads statements from the terminal.
func runSQL(ctx context.Context, args []string, sys IO) clidefs.ExitCode {
	var command, file string
	var hasCommand, hasFile bool
	own := []commandFlag{
		{name: "-c", value: &command, set: &hasCommand},
		{name: "-f", value: &file, set: &hasFile},
	}
	opts, err := parseRemote(clidefs.CommandSql, args, own, sys.LookupEnv, sys.StdoutTerminal)
	if err == nil && hasCommand && hasFile {
		err = usagef("-c and -f cannot be given together")
	}
	if err != nil {
		return fail(sys, sqlName, err)
	}
	db, closeIdle := newDatabaseClient(opts.addr)
	defer closeIdle()
	s := &session{db: db, opts: opts, out: newResultWriter(opts.format, sys.Stdout)}

	switch {
	case hasCommand:
		return runScript(ctx, s, command, sys)
	case hasFile:
		data, err := sys.ReadFile(file)
		if err != nil {
			return fail(sys, sqlName, fmt.Errorf("read the file of -f: %w", err))
		}
		return runScript(ctx, s, string(data), sys)
	case !sys.StdinTerminal:
		data, err := readAll(sys.Stdin)
		if err != nil {
			return fail(sys, sqlName, fmt.Errorf("read the standard input: %w", err))
		}
		return runScript(ctx, s, data, sys)
	}
	return runInteractive(ctx, s, sys)
}

func readAll(r io.Reader) (string, error) {
	var b strings.Builder
	_, err := io.Copy(&b, r)
	return b.String(), err
}

// runScript runs the statements of text in order. At the first statement
// that fails, it rolls back the open transaction and fails. A transaction
// that is still open at the end of the text is rolled back, and the run
// fails.
func runScript(ctx context.Context, s *session, text string, sys IO) clidefs.ExitCode {
	statements, rest := syntax.SplitScript(text)
	if !syntax.Blank(rest) {
		statements = append(statements, rest)
	}
	for i, sql := range statements {
		if err := s.run(ctx, sql); err != nil {
			err = fmt.Errorf("statement %d: %w", i+1, err)
			if s.inTx() {
				err = errors.Join(err, rolledBack(s))
			}
			return fail(sys, sqlName, err)
		}
	}
	if s.inTx() {
		return fail(sys, sqlName, errors.Join(errors.New("the text ended in a transaction"), rolledBack(s)))
	}
	return clidefs.ExitCode0
}

// rolledBack rolls back the open transaction, and returns an error that says
// so, or that the rollback failed.
func rolledBack(s *session) error {
	if err := s.abandon(); err != nil {
		return fmt.Errorf("the rollback of the open transaction failed: %w", rpcError("", err))
	}
	return errors.New("the open transaction was rolled back")
}

// runInteractive reads statements from the terminal, and runs each one when
// its ';' arrives. A failed statement does not end the run. At the end of the
// input, it rolls back the open transaction.
func runInteractive(ctx context.Context, s *session, sys IO) clidefs.ExitCode {
	in := bufio.NewReader(sys.Stdin)
	var pending string
	for {
		prompt := promptReady
		switch {
		case !syntax.Blank(pending):
			prompt = promptContinue
		case s.inTx():
			prompt = promptInTx
		}
		if _, err := fmt.Fprint(sys.Stderr, prompt); err != nil {
			return endInteractive(s, sys, err)
		}
		line, rerr := in.ReadString('\n')
		pending += line
		statements, rest := syntax.SplitScript(pending)
		pending = rest
		for _, sql := range statements {
			if err := s.run(ctx, sql); err != nil {
				if _, ok := errors.AsType[*statementError](err); !ok {
					return endInteractive(s, sys, err)
				}
				if e, _ := errors.AsType[*statementError](err); e.aborted {
					err = errors.Join(err, errors.New("the transaction was rolled back"))
				}
				if _, werr := fmt.Fprintf(sys.Stderr, "%s: %v\n", sqlName, err); werr != nil {
					return endInteractive(s, sys, werr)
				}
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				return endInteractive(s, sys, fmt.Errorf("read the standard input: %w", rerr))
			}
			return endInteractive(s, sys, nil)
		}
	}
}

// endInteractive ends the interactive mode: it rolls back the open
// transaction, and returns the exit code for err.
func endInteractive(s *session, sys IO, err error) clidefs.ExitCode {
	if s.inTx() {
		rb := rolledBack(s)
		if err == nil {
			if _, werr := fmt.Fprintf(sys.Stderr, "\n%s: %v\n", sqlName, rb); werr != nil {
				return clidefs.ExitCode1
			}
		} else {
			err = errors.Join(err, rb)
		}
	}
	if err != nil {
		return fail(sys, sqlName, err)
	}
	return clidefs.ExitCode0
}
