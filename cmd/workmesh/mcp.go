package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"syscall"

	"workmesh/internal/config"
	"workmesh/internal/mcp"
	"workmesh/internal/store"
)

func runMCP(args []string, _ io.Writer, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "workmesh mcp: load config: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbFlag := fs.String("db", cfg.DBPath, "SQLite database path")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	st, err := store.Open(*dbFlag)
	if err != nil {
		fmt.Fprintf(stderr, "workmesh mcp: open db %s: %v\n", *dbFlag, err)
		return 1
	}
	defer st.Close()

	srv := mcp.NewServer(st)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := srv.ServeStdio(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "workmesh mcp: %v\n", err)
		return 1
	}
	return 0
}
