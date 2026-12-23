// Package cli wires the wp-agent command line.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/spf13/cobra"
)

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	// The first Ctrl-C cancels the run, which still reports what it knows. After
	// that signals work as usual again, so a second one ends the program.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)
	// Without a handler, writing to a closed pipe ("wp-agent audit | head")
	// would end the program before it closes the connection.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)

	return run(ctx, os.Args[1:], os.Stdout, os.Stderr)
}

// run runs one command line and returns its exit code.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runCommand(ctx, newRootCmd(stdout, stderr), args, stdout, stderr)
}

// runCommand runs root with args and returns its exit code. With --output json
// standard output holds one JSON document whatever happens: the report, or the
// error document of a failure, even a panic.
func runCommand(ctx context.Context, root *cobra.Command, args []string, stdout, stderr io.Writer) (code int) {
	out := &countingWriter{w: stdout}
	root.SetOut(out)
	root.SetErr(stderr)
	root.SetArgs(args)
	asJSON := argsWantJSON(args)
	var running *cobra.Command
	// No command may define a PersistentPreRun of its own, which would shadow
	// this one (a test checks).
	root.PersistentPreRun = func(cmd *cobra.Command, _ []string) { running = cmd }
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		if !asJSON && !wantsJSON(running) {
			panic(r)
		}
		// The stack is for the person who reports the bug.
		_, _ = stderr.Write(debug.Stack())
		err := &exitError{code: exitIncomplete, kind: kindInternal, err: fmt.Errorf("internal error: %v", r)}
		code = finish(out, stderr, running, true, err)
	}()
	cmd, err := root.ExecuteContextC(ctx)
	return finish(out, stderr, cmd, asJSON || wantsJSON(cmd), err)
}

// tagline is the project's one-line description, as in the README and the
// repository's description.
const tagline = "An AI agent for WordPress sites, written in Go."

func newRootCmd(stdout, stderr io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:   "wp-agent",
		Short: tagline,
		Long: tagline + `

wp-agent connects to a site over SSH, or with docker exec, and works with
WP-CLI. Run a full audit, or ask it a question in plain English. Fixed rules
find the problems and decide their severity, then a Claude model investigates
the causes with read-only tools.`,
		// finish prints every error, once and without the usage text.
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().Bool("non-interactive", false, "never ask anything, whatever standard input is (a run is interactive only when this is absent and standard input is a terminal)")
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.AddCommand(newInitCmd(), newAuditCmd(), newAskCmd(), newVersionCmd())
	return root
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the wp-agent version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "wp-agent %s\n", version()); err != nil {
				return outputError(err)
			}
			return nil
		},
	}
}

// buildVersion is set by the release build with
// -ldflags "-X github.com/arielcr/wp-agent/internal/cli.buildVersion=v0.2.0".
// It stays empty in every other build.
var buildVersion string

// version reports the version a release build set, such as "v0.2.0". Without
// one it reports the version recorded in the build information: the module
// version of a `go install` build, or a pseudo-version taken from version
// control for a local build (Go 1.24 and later). It is "dev" only when no
// build information exists or it carries no version.
func version() string {
	if buildVersion != "" {
		return buildVersion
	}
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return info.Main.Version
}
