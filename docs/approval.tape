# Records docs/approval.gif: `wp-agent ask --approval confirm` against the
# demo site, updating akismet after a yes. It needs VHS
# (github.com/charmbracelet/vhs), Go, a running demo (`make demo-up`) and
# ANTHROPIC_API_KEY in the environment. Run it from the repository root with
# `make approval-gif`, which restores the demo with demo/seed.sh afterwards.
#
# Each recording is one real run of the default model, so it costs a few
# cents, and it really updates the demo's akismet. The config it writes caps
# the run at 10 turns and 100,000 tokens. wp-agent drops what was typed before
# its question, so the recording waits for "Run it?" before it answers. After
# the run it goes back to the top, then down to the "Changes" section.

Output docs/approval.gif

Require go
Require docker

Set Shell "bash"
Set FontSize 14
Set Columns 101
Set Rows 30
Set Padding 12
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms
Set Framerate 20

# Build the binary from this checkout and put it first on the PATH. Then give
# it a config of its own, in a private temp directory: only the demo site and
# the caps, so the recording never reads your own config.
Hide
Type 'go build -o bin/wp-agent ./cmd/wp-agent && export PATH="$PWD/bin:$PATH" && export XDG_CONFIG_HOME="$(mktemp -d)" && mkdir -m 700 "$XDG_CONFIG_HOME/wp-agent" && (umask 077 && printf "%s\n" "sites:" "  demo:" "    url: http://localhost:8080" "    transport: docker" "    docker:" "      container: wp-agent-demo-cli" "    path: /var/www/html" "limits:" "  max_iterations: 10" "  max_tokens: 100000" > "$XDG_CONFIG_HOME/wp-agent/config.yaml") && clear'
Enter
Wait
Show

Sleep 500ms
Type 'wp-agent ask --site demo --approval confirm "Update akismet to its latest version."'
Sleep 600ms
Enter

# Answer only once the question is on the screen.
Wait+Screen@180s /Run it\?/
Sleep 2s
Type "y"
Sleep 600ms
Enter

# Wait for the prompt, then show the top of the output and the changes.
Wait@180s
Hide
ScrollUp 300
Show
Sleep 5s

Hide
ScrollDown 15
Show
Sleep 6s
