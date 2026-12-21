// Command wp-agent audits WordPress sites over SSH.
package main

import (
	"os"

	"github.com/arielcr/wp-agent/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
