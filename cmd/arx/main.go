package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	configureTermuxResolver()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := Execute(ctx, NewApp(), os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "arx: %v\n", err)
		os.Exit(1)
	}
}
