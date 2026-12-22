package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/arielcr/wp-agent/internal/domain"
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
	err  error
}

func (e *exitError) Error() string {
	if e.err == nil {
		return fmt.Sprintf("exit code %d", e.code)
	}
	return e.err.Error()
}

func (e *exitError) Unwrap() error { return e.err }

func usageError(err error) error { return &exitError{code: exitUsage, err: err} }

func incompleteError(err error) error { return &exitError{code: exitIncomplete, err: err} }

// finish prints the error that cmd ended with, if any, and returns the exit
// code of the program.
func finish(stderr io.Writer, cmd *cobra.Command, err error) int {
	if err == nil {
		return exitOK
	}
	var e *exitError
	if !errors.As(err, &e) {
		// Our commands only return an exitError, so this one is cobra's: an
		// unknown command, an unknown flag or an argument too many.
		e = &exitError{code: exitUsage, err: fmt.Errorf("%w\nRun \"%s --help\" to see what it accepts", err, cmd.CommandPath())}
	}
	if e.err != nil {
		printError(stderr, e.err)
	}
	return e.code
}

// printError prints an error, which can quote what a host said.
func printError(stderr io.Writer, err error) {
	_, _ = fmt.Fprintf(stderr, "wp-agent: %s\n", sanitize.KeepHosts(err.Error()))
}
