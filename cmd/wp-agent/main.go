// Command wp-agent audits WordPress sites over SSH.
package main

import (
	"os"
	_ "time/tzdata" // zone names in error logs work on machines without a zone database

	"github.com/arielcr/wp-agent/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
