package cli

import (
	"errors"
	"io"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/render"
)

// outputFlag is the value of --output: how the report is written to standard
// output. Its zero value is text.
type outputFlag string

// Formats of --output.
const (
	outputText outputFlag = "text"
	outputJSON outputFlag = "json"
)

// String implements pflag.Value.
func (f *outputFlag) String() string {
	if *f == "" {
		return string(outputText)
	}
	return string(*f)
}

// Set implements pflag.Value.
func (f *outputFlag) Set(s string) error {
	switch outputFlag(s) {
	case outputText, outputJSON:
		*f = outputFlag(s)
		return nil
	}
	return errors.New("want text or json")
}

// Type implements pflag.Value. Help shows it as the kind of value.
func (*outputFlag) Type() string { return "format" }

// outputFlagHelp is the help of --output, which audit and ask share.
const outputFlagHelp = "report format on standard output: text, or json for scripts and CI (see docs/json-output.md). Progress always goes to standard error as text"

// addOutputFlag adds --output to cmd.
func addOutputFlag(cmd *cobra.Command, f *outputFlag) {
	cmd.Flags().Var(f, "output", outputFlagHelp)
}

// wantsJSON reports whether cmd was told to write JSON.
func wantsJSON(cmd *cobra.Command) bool {
	if cmd == nil {
		return false
	}
	f := cmd.Flags().Lookup("output")
	return f != nil && f.Value.String() == string(outputJSON)
}

// argsWantJSON reports whether the raw arguments ask for --output json, up to a
// "--". It lets a command line that doesn't parse still get the JSON error
// document, which cobra can't tell once it has failed. Only json counts: the
// user didn't ask for JSON with anything else.
func argsWantJSON(args []string) bool {
	for i, a := range args {
		switch {
		case a == "--":
			return false
		case a == "--output=json":
			return true
		case a == "--output" && i+1 < len(args) && args[i+1] == "json":
			return true
		}
	}
	return false
}

// writeReport writes the report to standard output in the format of --output.
// Every error it returns is an *exitError.
func writeReport(stdout io.Writer, report domain.Report, format outputFlag) error {
	var err error
	if format == outputJSON {
		err = render.JSON(stdout, report)
	} else {
		err = render.Text(stdout, report, useColor(stdout))
	}
	if err != nil {
		return outputError(err)
	}
	return nil
}

// isInteractive reports whether the command may ask the user something: only
// when --non-interactive is absent and its standard input is a terminal.
// Everything that would prompt, now or later, asks this and nothing else.
func isInteractive(cmd *cobra.Command) bool {
	nonInteractive, _ := cmd.Flags().GetBool("non-interactive")
	return interactiveWith(nonInteractive, cmd.InOrStdin(), isTerminal)
}

// interactiveWith is isInteractive with the terminal check as a parameter, so
// that a test can say what is a terminal.
func interactiveWith(nonInteractive bool, stdin io.Reader, terminal func(io.Reader) bool) bool {
	return !nonInteractive && stdin != nil && terminal(stdin)
}

// isTerminal reports whether r is a terminal. A pipe, a file and a character
// device that isn't a terminal, such as /dev/null, which cron and many CI
// systems give as standard input, or /dev/zero, are not.
func isTerminal(r io.Reader) bool { return fileIsTerminal(r) }

// fileIsTerminal reports whether v, a reader or a writer, is a terminal.
func fileIsTerminal(v any) bool {
	f, ok := v.(interface{ Fd() uintptr })
	return ok && term.IsTerminal(int(f.Fd())) //nolint:gosec // A file descriptor fits an int.
}
