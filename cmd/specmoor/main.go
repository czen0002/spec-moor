package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/czen/specmoor/cmd/specmoor/commands"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := commands.Execute(ctx, version)
	stop()
	os.Exit(code)
}
