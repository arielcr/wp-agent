# Records docs/demo.gif, the terminal recording at the top of the README:
# `wp-agent audit --no-llm` against the demo site. It needs VHS
# (github.com/charmbracelet/vhs), Go and a running demo (`make demo-up`).
# Run it from the repository root with `make demo-gif`.
#
# The audit only reads the demo, and needs no API key. The report is longer
# than the screen, so after the run the recording shows it a page at a time:
# the command, the progress and the first findings, then the rest.

Output docs/demo.gif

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

# Build the binary from this checkout and put it first on the PATH.
Hide
Type 'go build -o bin/wp-agent ./cmd/wp-agent && export PATH="$PWD/bin:$PATH" && clear'
Enter
Wait
Show

Sleep 500ms
Type "wp-agent audit --no-llm --site demo --config config.example.yaml"
Sleep 600ms
Enter

# Wait for the prompt, then go back to the top of the output.
Wait@30s
Hide
ScrollUp 100
Show
Sleep 6s

Hide
ScrollDown 27
Show
Sleep 5s

Hide
ScrollDown 100
Show
Sleep 3s
