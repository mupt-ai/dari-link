// dlink lets apps approved in Dari Link use the plans and local models on this
// computer.
package main

import (
	"os"

	"github.com/mupt-ai/dari-link/internal/cli"
)

// version is injected at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	os.Exit(cli.Execute(version))
}
