package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/deepworx/minos/internal/cli"
)

// version is set by the linker in release builds.
var version = devVersion

func main() {
	// The first Ctrl-C cancels the context, so that a rollout finishes its
	// current step and reports. Then the default handling returns, and a
	// second Ctrl-C exits at once.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	info, _ := debug.ReadBuildInfo()
	err := cli.NewRootCommand(resolveVersion(version, info)).ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
