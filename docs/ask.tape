# Records docs/ask.gif: `wp-agent ask` against the demo site, with the tool
# calls the model makes and the start of its answer. It needs VHS
# (github.com/charmbracelet/vhs), Go, a running demo (`make demo-up`) and
# ANTHROPIC_API_KEY in the environment. Run it from the repository root with
# `make ask-gif`.
#
# Each recording is one real run of the default model, so it costs a few
# cents. The config it writes caps the run at 10 turns and 100,000 tokens.
# The report is longer than the screen, so after the run the recording goes
# back to the top: the command, the tool calls and the start of the answer.

Output docs/ask.gif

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
Type 'wp-agent ask --site demo "Why is the site slow?"'
Sleep 600ms
Enter

# Wait for the prompt, then go back to the top of the output.
Wait@180s
Hide
ScrollUp 300
Show
Sleep 8s
