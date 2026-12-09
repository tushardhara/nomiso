// Command nomiso is the Nōmiso CLI. The commands live in internal/cli; so
// far they are login, whoami, logout and version (docs/PRD.md sections 9
// and 11).
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/tushardhara/nomiso/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Run(ctx, os.Args[1:], cli.Env{})
	stop()
	os.Exit(code)
}
