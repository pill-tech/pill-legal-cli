// Command pill-legal is a read-only client for official legal data services.
package main

import (
	"os"

	"github.com/pill-tech/pill-legal-cli/internal/cli"
)

// version is overridden at release build time with -X main.version=<v>.
var version = "0.1.0"

func main() {
	os.Exit(cli.Main(version, os.Args[1:], os.Stdout, os.Stderr))
}
