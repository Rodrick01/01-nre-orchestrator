// Command reconciler reads the fabric inventory from NetBox and reconciles every node
// once.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"datacenter-reconciler/internal/config"
	"datacenter-reconciler/internal/engine"
	"datacenter-reconciler/internal/netbox"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}

	client := netbox.NewHTTPClient(cfg.NetboxURL, cfg.NetboxToken)
	reconciler := engine.NewReconciler(logger, client, cfg.MaxWorkers, cfg.NodeTimeout)

	if err := reconciler.Run(ctx); err != nil {
		logger.Error("reconciliation failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
}
