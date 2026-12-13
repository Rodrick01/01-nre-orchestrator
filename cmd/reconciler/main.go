// Command reconciler reads the fabric inventory from NetBox and reconciles every node
// once over gNMI. It exits with an error when a node could not be reconciled.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Rodrick01/01-nre-orchestrator/internal/config"
	"github.com/Rodrick01/01-nre-orchestrator/internal/engine"
	"github.com/Rodrick01/01-nre-orchestrator/internal/fabric"
	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
	"github.com/Rodrick01/01-nre-orchestrator/internal/netbox"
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
	gnmiCfg, err := gnmiclient.ConfigFromEnv()
	if err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	if gnmiCfg.SkipVerify {
		logger.Warn("GNMI_TLS_SKIP_VERIFY is set: the certificates of the routers are not verified")
	}

	client := netbox.NewHTTPClient(cfg.NetboxURL, cfg.NetboxToken)
	controller := fabric.NewController(logger, gnmiCfg)
	reconciler := engine.NewReconciler(logger, client, controller, cfg.MaxWorkers, cfg.NodeTimeout)

	if err := reconciler.Run(ctx); err != nil {
		logger.Error("reconciliation failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
}
