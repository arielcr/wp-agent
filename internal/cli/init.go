package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

// configDocs is where the configuration is documented, for a person who has
// only the binary.
const configDocs = "https://github.com/arielcr/wp-agent/blob/main/docs/configuration.md"

// initTestTimeout bounds the connection test: opening the connection and the
// one command.
const initTestTimeout = 60 * time.Second

// initOptions are the flags of the init command.
type initOptions struct {
	config string
	output outputFlag
}

// initDeps are what init needs from outside, which tests replace.
type initDeps struct {
	wire wireFunc
	// env reads XDG_CONFIG_HOME, and is what Load gets: init checks the file
	// itself, not the WP_AGENT_ variables of this shell.
	env  func(string) string
	load func(config.Options) (config.Config, error)
}

func defaultInitDeps() initDeps {
	return initDeps{
		wire: wire,
		env: func(k string) string {
			if k == "XDG_CONFIG_HOME" {
				return os.Getenv(k)
			}
			return ""
		},
		load: config.Load,
	}
}

func newInitCmd() *cobra.Command {
	var opts initOptions
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up your first site by answering a few questions",
		Long: `Init asks for the site's name, how to reach it (SSH or docker exec), the
WordPress path on the server and the site's URL. It tests the connection with
one read-only command, "wp core version", and writes the site to the global
config file, which is ~/.config/wp-agent/config.yaml unless --config names
another. An existing file keeps its comments and order: the site is added under
"sites:". Init never calls a model, and it never asks for or stores a secret.

wp_path, error_log, notes and http_auth are not asked: the last message says
how to add them. It needs a terminal: with --non-interactive, or when standard
input is not a terminal, it exits with code 2. It doesn't lock the file, so an
edit made by hand while init runs can be lost.

Exit codes:
  0  the site was saved
  2  usage or configuration error: no terminal, the input ended (end of input)
     before the questions were answered, or the config can't take the site
  3  not complete: Ctrl-C, or the connection test failed and the site was not saved`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := defaultInitDeps()
			if !isInteractive(cmd) {
				return usageError(notInteractiveError(opts, deps.env))
			}
			return runInit(cmd.Context(), opts, deps, cmd.InOrStdin(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.config, "config", "", "write this configuration file instead of ~/.config/wp-agent/config.yaml")
	f.Var(&opts.output, "output", "with json, a failure is a JSON error document on standard output (see docs/json-output.md). init has no report")
	return cmd
}

// notInteractiveError is what init says when it can't ask questions.
func notInteractiveError(opts initOptions, env func(string) string) error {
	where := ""
	if path, err := initPath(opts, env); err == nil {
		where = ": " + path
	}
	return fmt.Errorf("init asks questions, so it needs a terminal. Edit the config file instead%s (see %s)", where, configDocs)
}

// initPath is the file init writes.
func initPath(opts initOptions, env func(string) string) (string, error) {
	if opts.config != "" {
		return opts.config, nil
	}
	return config.GlobalPath(env)
}

// runInit asks for the first site, tests it and writes it to the config. The
// conversation goes to out, which is standard error: only a report goes to
// standard output, and init has none. Every error it returns is an *exitError.
func runInit(ctx context.Context, opts initOptions, deps initDeps, stdin io.Reader, out io.Writer) error {
	path, err := initPath(opts, deps.env)
	if err != nil {
		return configError(err)
	}
	target, err := resolveConfigPath(path)
	if err != nil {
		return configError(fmt.Errorf("can't read the config file %s: %w", path, err))
	}
	loadOpts := config.Options{Explicit: opts.config, Env: deps.env}

	// What is there now. An existing file must load before it is changed: init
	// adds a site to a config that works, and doesn't repair one.
	var (
		original []byte
		mode     = fs.FileMode(0o600)
		existing = map[string]config.Site{}
	)
	isNew := false
	info, err := os.Stat(target)
	switch {
	case err == nil:
		if !info.Mode().IsRegular() {
			return configError(fmt.Errorf("the config file %s is not a regular file", path))
		}
		cfg, err := deps.load(loadOpts)
		if err != nil {
			return configError(fmt.Errorf("%w\nInit adds a site to a config that loads. Fix the file first", err))
		}
		existing = cfg.Sites
		mode = info.Mode().Perm()
		if original, err = os.ReadFile(target); err != nil { //nolint:gosec // The user chose this config path.
			return configError(fmt.Errorf("can't read the config file %s: %w", path, err))
		}
	case errors.Is(err, fs.ErrNotExist):
		isNew = true
	default:
		return configError(fmt.Errorf("can't read the config file %s: %w", path, err))
	}

	// A config that can't take the site is found as soon as the name is known,
	// before the other questions and the connection test.
	created := missingDirs(filepath.Dir(target))
	canChange := func(name string, replace bool) error {
		probe := siteAnswers{Name: name, Transport: config.TransportSSH, Host: "placeholder", Path: "/", URL: "https://example.com"}
		text, err := addSite(string(original), probe, replace)
		if err != nil {
			return configError(err)
		}
		// What Load would refuse is found now, with Load's own checks.
		if err := config.CheckText(path, []byte(text)); err != nil {
			return configError(fmt.Errorf("%w\n%s", err, handEdit))
		}
		for _, d := range existingDirs(path, target) {
			if err := config.CheckDir(d); err != nil {
				return configError(err)
			}
		}
		if err := checkWritable(filepath.Dir(target)); err != nil {
			return configError(fmt.Errorf("can't write the config file %s: %w", path, err))
		}
		return nil
	}

	p := &prompter{ctx: ctx, in: bufio.NewReader(stdin), out: out}
	answers, replace, err := askSite(p, path, existing, canChange)
	if err != nil {
		return err
	}
	verified, err := testConnection(ctx, deps, answers, p)
	if err != nil {
		return err
	}

	updated, err := addSite(string(original), answers, replace)
	if err != nil {
		return configError(err)
	}
	if err := writeFileAtomically(target, []byte(updated), mode); err != nil {
		return configError(fmt.Errorf("can't write the config file %s: %w", path, err))
	}
	if err := checkWritten(deps, loadOpts, answers); err != nil {
		return restore(target, original, mode, isNew, created, path, err)
	}
	finalMessage(out, opts, path, answers, verified)
	return nil
}

// askSite asks the five questions, in order. replace is true when the user
// agreed to replace a site of the same name.
func askSite(p *prompter, path string, existing map[string]config.Site, canChange func(name string, replace bool) error) (a siteAnswers, replace bool, err error) {
	for {
		if a.Name, err = p.askValid("Site name: ", config.CheckSiteName); err != nil {
			return a, false, err
		}
		if _, ok := existing[a.Name]; !ok {
			break
		}
		if p.confirm(fmt.Sprintf("A site named %q already exists in %s. Replace it? Everything about it, such as its notes, is replaced too. [y/N]: ", a.Name, path)) {
			replace = true
			break
		}
		if p.ctx.Err() != nil {
			return a, false, p.failure(p.ctx.Err())
		}
		_, _ = fmt.Fprintln(p.out, "Pick another name.")
	}
	if err := canChange(a.Name, replace); err != nil {
		return a, false, err
	}

	transport, err := p.askValid(`Transport, "ssh" or "docker" [ssh]: `, func(s string) string {
		switch strings.ToLower(s) {
		case "", config.TransportSSH, config.TransportDocker:
			return ""
		}
		return fmt.Sprintf("transport is %q, but it must be %q or %q", s, config.TransportSSH, config.TransportDocker)
	})
	if err != nil {
		return a, false, err
	}
	a.Transport = strings.ToLower(transport)
	if a.Transport == "" {
		a.Transport = config.TransportSSH
	}

	if a.Transport == config.TransportDocker {
		a.Host, err = p.askValid("Container name, as docker ps shows it: ", config.CheckContainer)
	} else {
		a.Host, err = p.askValid("SSH host, an alias from ~/.ssh/config or user@host: ", config.CheckSSHHost)
	}
	if err != nil {
		return a, false, err
	}
	if a.Path, err = p.askValid("WordPress path on the server, such as /var/www/html: ", config.CheckWordPressPath); err != nil {
		return a, false, err
	}
	a.URL, err = p.askValid("Site URL, such as https://example.com: ", config.CheckURL)
	return a, replace, err
}

// testConnection opens the connection and reads the WordPress version, the
// one command that proves WP-CLI runs and WordPress is at the path. It reports
// the outcome. On failure it offers to save anyway, and returns an error
// unless the user says yes. verified is whether the test passed.
func testConnection(ctx context.Context, deps initDeps, a siteAnswers, p *prompter) (verified bool, err error) {
	_, _ = fmt.Fprintf(p.out, "Testing the connection to %s...\n", a.Host)
	version, testErr := readVersion(ctx, deps, a, p.out)
	if testErr == nil {
		_, _ = fmt.Fprintf(p.out, "Connected. WordPress %s is at %s.\n", version, a.Path)
		return true, nil
	}
	if ctx.Err() != nil {
		_, _ = fmt.Fprintln(p.out)
		return false, interruptedError()
	}
	_, _ = fmt.Fprintln(p.out, sanitize.KeepHosts(testErr.Error()))
	if p.confirm("Save the site anyway? [y/N]: ") {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, interruptedError()
	}
	return false, &exitError{code: exitIncomplete, kind: kindConnection, err: errors.New("the connection test failed, so the site was not saved")}
}

// readVersion runs the connection test and closes the connection. A close
// error goes to out, the writer of the conversation.
func readVersion(ctx context.Context, deps initDeps, a siteAnswers, out io.Writer) (string, error) {
	conn, set, err := deps.wire(a.site(), true)
	if err != nil {
		return "", fmt.Errorf("Could not set up the connection: %w", err) //nolint:staticcheck // A sentence for the user.
	}
	ctx, cancel := context.WithTimeout(ctx, initTestTimeout)
	defer cancel()
	defer func() {
		if err := conn.Close(); err != nil {
			printError(out, err)
		}
	}()
	if err := open(ctx, conn, slog.New(slog.DiscardHandler)); err != nil {
		return "", err
	}
	v, err := set.WordPressVersion(ctx)
	if err != nil {
		return "", fmt.Errorf("Could not read the WordPress version: %w", err) //nolint:staticcheck // A sentence for the user.
	}
	return v, nil
}

// checkWritten checks that the file Load reads has the site as answered.
func checkWritten(deps initDeps, opts config.Options, a siteAnswers) error {
	cfg, err := deps.load(opts)
	if err != nil {
		return err
	}
	if s, ok := cfg.Sites[a.Name]; !ok || !a.matches(s) {
		return fmt.Errorf("the file does not hold site %q as answered", a.Name)
	}
	return nil
}

// restore puts the original file back after Load refused the new one, or
// removes the file when there was none.
func restore(target string, original []byte, mode fs.FileMode, isNew bool, created []string, path string, cause error) error {
	var err error
	if isNew {
		err = os.Remove(target)
		// The directories init made for it go too, when they are empty.
		for _, d := range created {
			if os.Remove(d) != nil {
				break
			}
		}
	} else {
		err = writeFileAtomically(target, original, mode)
	}
	switch {
	case err != nil:
		return configError(fmt.Errorf("the config file %s was written, but Load refuses it: %w. Putting back the original failed too (%w): check the file by hand", path, cause, err))
	case isNew:
		return configError(fmt.Errorf("the config file %s was written, but Load refuses it: %w. The file didn't exist before, so it was removed", path, cause))
	}
	return configError(fmt.Errorf("the config file %s was written, but Load refuses it: %w. The original file is back", path, cause))
}

// missingDirs lists the directories that don't exist yet on the way to dir,
// the deepest first: the ones a write creates.
func missingDirs(dir string) []string {
	var missing []string
	for {
		if _, err := os.Stat(dir); err == nil {
			return missing
		}
		missing = append(missing, dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			return missing
		}
		dir = parent
	}
}

// existingDirs are the directories that Load checks for a config file, the
// one of the link and the one of the file it points to, when they exist.
func existingDirs(path, target string) []string {
	var dirs []string
	link, err := filepath.Abs(path)
	if err != nil {
		link = path
	}
	for _, d := range []string{filepath.Dir(target), filepath.Dir(link)} {
		if _, err := os.Stat(d); err == nil && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// checkWritable checks that a file can be created in dir, or in the nearest
// directory above it that exists, where a write would create dir.
func checkWritable(dir string) error {
	if m := missingDirs(dir); len(m) > 0 {
		dir = filepath.Dir(m[len(m)-1])
	}
	f, err := os.CreateTemp(dir, ".wp-agent-probe-*.tmp")
	if err != nil {
		return err
	}
	_ = f.Close()
	return os.Remove(f.Name())
}

// finalMessage says what was saved and what to do next.
func finalMessage(out io.Writer, opts initOptions, path string, a siteAnswers, verified bool) {
	audit := "wp-agent audit --site " + a.Name + " --no-llm"
	if opts.config != "" {
		audit = "wp-agent audit --config " + displayArg(opts.config) + " --site " + a.Name + " --no-llm"
	}
	p := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }
	p("")
	p("Saved site %q to %s.", a.Name, path)
	if !verified {
		p("The site is saved, but its connection is not tested: run the audit below to find out whether it works.")
	}
	p("")
	p("Audit it now, with no API key:")
	p("  %s", audit)
	p("")
	p("For the investigation by Claude, give wp-agent credentials: set ANTHROPIC_API_KEY, or run `ant auth login`.")
	p("")
	p("Init never asks for a password, key or token. To add more to the site, edit %s:", path)
	p("  wp_path    where WP-CLI is installed, if it is not on the PATH of the server")
	p("  error_log  the PHP error log")
	p("  notes      a file with context for the model, inside the config directory")
	p("  http_auth  for a site behind basic auth: the names of two environment variables that hold")
	p("             the login, never the values")
	env := envPrefix(a.Name)
	p("               http_auth:")
	p("                 username_env: %s_USER", env)
	p("                 password_env: %s_PASSWORD", env)
	p("See %s", configDocs)
}

// envPrefix is a site name as the start of an environment variable name.
func envPrefix(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := b.String()
	if s[0] >= '0' && s[0] <= '9' {
		return "SITE_" + s
	}
	return s
}

// displayArg quotes a path in a command shown to the user, when it needs it.
func displayArg(s string) string {
	if strings.ContainsAny(s, " \t'\"$&;|<>()*?[]{}!\\`#~") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// prompter asks questions on out and reads the answers from in, a line at a
// time.
type prompter struct {
	ctx context.Context //nolint:containedctx // A prompt waits for input until the run is interrupted.
	in  *bufio.Reader
	out io.Writer
}

type lineResult struct {
	line string
	err  error
}

// readLine reads one line, without its line break. It returns the context's
// error when that ends first, because a read of a terminal can't be stopped.
func (p *prompter) readLine() (string, error) {
	if err := p.ctx.Err(); err != nil {
		return "", err
	}
	ch := make(chan lineResult, 1)
	go func() {
		line, err := p.in.ReadString('\n')
		ch <- lineResult{line, err}
	}()
	select {
	case <-p.ctx.Done():
		return "", p.ctx.Err()
	case r := <-ch:
		if r.err != nil && (!errors.Is(r.err, io.EOF) || r.line == "") {
			return "", r.err
		}
		return strings.TrimSpace(r.line), nil
	}
}

// failure turns the error of a read into the error of the command: nothing
// was written.
func (p *prompter) failure(err error) error {
	_, _ = fmt.Fprintln(p.out)
	if errors.Is(err, io.EOF) {
		return usageError(errors.New("the input ended before the questions were answered, so nothing was written"))
	}
	if p.ctx.Err() != nil {
		return interruptedError()
	}
	return usageError(fmt.Errorf("can't read the answer: %w, so nothing was written", err))
}

// askValid asks until check accepts the answer, and says why when it doesn't.
func (p *prompter) askValid(prompt string, check func(string) string) (string, error) {
	for {
		_, _ = fmt.Fprint(p.out, prompt)
		line, err := p.readLine()
		if err != nil {
			return "", p.failure(err)
		}
		if reason := check(line); reason != "" {
			_, _ = fmt.Fprintln(p.out, "  "+reason)
			continue
		}
		return line, nil
	}
}

// confirm asks a yes or no question. Only "y" or "yes", in any case, is a yes:
// an empty answer, anything else, the end of the input and Ctrl-C are no.
func (p *prompter) confirm(prompt string) bool {
	_, _ = fmt.Fprint(p.out, prompt)
	line, err := p.readLine()
	if err != nil {
		_, _ = fmt.Fprintln(p.out)
		return false
	}
	return strings.EqualFold(line, "y") || strings.EqualFold(line, "yes")
}
