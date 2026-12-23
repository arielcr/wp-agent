package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/render"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

// Exit codes of the program.
const (
	exitOK         = 0
	exitFindings   = 1 // a finding at or above --fail-on
	exitUsage      = 2 // a usage or configuration error
	exitIncomplete = 3 // no connection, or facts that could not be read
)

// exitCode returns the exit code of an audit. Only the findings of the rules
// and the facts that failed count, never the model's investigation. A failOn of
// 0 means that no finding counts.
func exitCode(r domain.Report, failOn domain.Severity) int {
	for _, f := range r.Findings {
		if failOn != 0 && f.Severity >= failOn {
			return exitFindings
		}
	}
	for _, s := range r.NotEvaluated {
		for _, m := range s.Missing {
			if m.Failed {
				return exitIncomplete
			}
		}
	}
	return exitOK
}

// askExitCode returns the exit code of an ask: 0 with an answer and 3 without
// one. Findings never change it.
func askExitCode(r domain.Report) int {
	if strings.TrimSpace(r.Summary) == "" {
		return exitIncomplete
	}
	return exitOK
}

// exitError is how a command ends the program with a code other than 0. A nil
// err prints nothing: the report already says why.
type exitError struct {
	code int
	// kind says what failed, for the JSON error document: one of the error
	// kinds below.
	kind string
	err  error
}

func (e *exitError) Error() string {
	if e.err == nil {
		return fmt.Sprintf("exit code %d", e.code)
	}
	return e.err.Error()
}

func (e *exitError) Unwrap() error { return e.err }

// Kinds of error, as the JSON error document names them. All but kindOutput are part of the
// contract of schema version 1.
const (
	kindUsage       = "usage"       // a wrong flag, argument or question
	kindConfig      = "config"      // the configuration, the site or the credentials
	kindConnection  = "connection"  // no connection to the site
	kindInterrupted = "interrupted" // init was stopped by Ctrl-C or SIGTERM, and wrote nothing
	kindOutput      = "output"      // the report could not be written: never put on stdout, and not in the JSON contract
	kindInternal    = "internal"    // a bug: the program panicked
)

func usageError(err error) error { return &exitError{code: exitUsage, kind: kindUsage, err: err} }

// configError is a problem with the configuration, the site or the
// credentials. It ends the program with the code of a usage error.
func configError(err error) error { return &exitError{code: exitUsage, kind: kindConfig, err: err} }

// interruptedError is init stopped by Ctrl-C or SIGTERM. Nothing was written.
func interruptedError() error {
	return &exitError{code: exitIncomplete, kind: kindInterrupted, err: errors.New("interrupted, so nothing was written")}
}

func connectionError(err error) error {
	return &exitError{code: exitIncomplete, kind: kindConnection, err: err}
}

func outputError(err error) error {
	return &exitError{code: exitIncomplete, kind: kindOutput, err: err}
}

// finish prints the error that cmd ended with, if any, and returns the exit
// code of the program. With --output json and nothing written to standard
// output yet, it also writes the error document there, so that standard output
// is JSON whatever happens.
func finish(stdout *countingWriter, stderr io.Writer, cmd *cobra.Command, asJSON bool, err error) int {
	if err == nil {
		return exitOK
	}
	var e *exitError
	if !errors.As(err, &e) {
		// Our commands only return an exitError, so this one is cobra's: an
		// unknown command, an unknown flag or an argument too many.
		e = &exitError{code: exitUsage, kind: kindUsage, err: fmt.Errorf("%w\nRun \"%s --help\" to see what it accepts", err, cmd.CommandPath())}
	}
	if e.err != nil {
		printError(stderr, e.err)
		// After a failed write there is nothing to add to standard output.
		if asJSON && stdout.n == 0 && e.kind != kindOutput {
			_ = render.JSONError(stdout, e.kind, e.err.Error(), e.code)
		}
	}
	return e.code
}

// countingWriter counts what is written through it, so that no document
// follows another on standard output.
type countingWriter struct {
	w io.Writer
	n int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += n
	return n, err
}

// printError prints an error, which can quote what a host said.
func printError(stderr io.Writer, err error) {
	_, _ = fmt.Fprintf(stderr, "wp-agent: %s\n", sanitize.KeepHosts(err.Error()))
}
