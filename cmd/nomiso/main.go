// Command nomiso is the Nōmiso CLI. The commands live in internal/cli:
// login, whoami, logout, capture, flush, pause, resume, hook, schedule,
// doctor and version (docs/PRD.md sections 9 and 11).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tushardhara/nomiso/internal/cli"
)

// captureDeadline is the last word on `nomiso capture`'s time: a hook must
// return within Codex's 1-second SessionEnd default (PRD 11.1), so whatever
// capture is doing then, the process exits 0. Capture writes files by
// rename, so stopping it leaves the spool and checkpoints consistent.
const captureDeadline = 900 * time.Millisecond

func main() {
	if len(os.Args) > 1 && os.Args[1] == "capture" {
		time.AfterFunc(captureDeadline, func() { os.Exit(0) })
	}
	// SIGTERM (launchd stopping the flush job, or kill) cancels like ^C, so
	// a running summariser's process group is killed rather than left
	// working after nomiso is gone.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], cli.Env{})
	stop()
	os.Exit(code)
}
