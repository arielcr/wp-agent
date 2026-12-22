// Package wpcli builds WP-CLI argument lists and decodes their output. It
// runs nothing: executing a command is up to the caller.
package wpcli

// Builder builds WP-CLI command lines for one site.
type Builder struct {
	// Bin is the WP-CLI executable. Empty means "wp", found through PATH.
	Bin string
	// Path is the WordPress directory, passed as --path.
	Path string
	// CLIContext passes --context=cli, so WordPress loads as for any
	// command-line run, with no user logged in. WP-CLI 3.0's default context
	// runs plugin and theme commands as the first administrator instead: it
	// logs that user in, which writes a session to the database, and loads
	// wp-admin, whose hooks refresh update data. A wp-cli.yml can choose that
	// context for every command. Only WP-CLI 2.6 and later know the flag:
	// with older versions, commands such as "db size" fail with "unknown
	// --context parameter".
	CLIContext bool
}

// Args returns the command line for a WP-CLI subcommand with JSON output.
//
// Unless loadCode is true, plugins and themes are skipped so the command runs
// as little site code as possible.
func (b Builder) Args(loadCode bool, sub ...string) []string {
	argv := b.global(loadCode)
	argv = append(argv, sub...)
	return append(argv, "--format=json")
}

// CoreVersion returns the command line for "wp core version", the one call
// that has no JSON output.
func (b Builder) CoreVersion() []string {
	return append(b.global(false), "core", "version")
}

func (b Builder) global(loadCode bool) []string {
	bin := b.Bin
	if bin == "" {
		bin = "wp"
	}
	argv := []string{bin, "--path=" + b.Path, "--no-color"}
	if b.CLIContext {
		argv = append(argv, "--context=cli")
	}
	if !loadCode {
		argv = append(argv, "--skip-plugins", "--skip-themes")
	}
	return argv
}
