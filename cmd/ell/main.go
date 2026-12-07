// Command ell is the Envoy Little Language CLI binary translating
// bidirectionally between ELL (.ell) and Envoy xDS v3 configurations.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/envoy-little-lang/ell/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], cli.DefaultIO())
	stop()
	os.Exit(code)
}
