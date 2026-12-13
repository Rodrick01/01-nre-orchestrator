// Command seed fills an empty NetBox with the inventory of the lab in topology.yaml: one
// site and the four routers, with the manufacturer, the device types and the roles that
// NetBox asks for before it accepts a device.
//
// It waits for NetBox to answer, and it creates only what is missing.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/config"
	"github.com/Rodrick01/01-nre-orchestrator/internal/netbox"
)

const (
	site         = "Lab"
	manufacturer = "Nokia"
)

// labDevices mirrors the nodes of topology.yaml. The roles are the ones the reconciler
// asks NetBox for.
var labDevices = []netbox.SeedDevice{
	{Name: "spine1", Role: "spine", Manufacturer: manufacturer, Model: "7220 IXR-D3L"},
	{Name: "spine2", Role: "spine", Manufacturer: manufacturer, Model: "7220 IXR-D3L"},
	{Name: "leaf1", Role: "leaf", Manufacturer: manufacturer, Model: "7220 IXR-D2L"},
	{Name: "leaf2", Role: "leaf", Manufacturer: manufacturer, Model: "7220 IXR-D2L"},
}

func main() {
	wait := flag.Duration("wait", 10*time.Minute, "how long to wait for NetBox to answer")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	seeder := netbox.NewSeeder(cfg.NetboxURL, cfg.NetboxToken)

	logger.Info("waiting for NetBox", slog.String("url", cfg.NetboxURL), slog.String("wait", wait.String()))
	waitCtx, cancel := context.WithTimeout(ctx, *wait)
	defer cancel()
	if err := seeder.WaitReady(waitCtx, 5*time.Second); err != nil {
		logger.Error("NetBox is not ready", slog.String("error", err.Error()))
		os.Exit(1)
	}

	result, err := seeder.Seed(ctx, site, labDevices)
	if err != nil {
		logger.Error("seeding failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("inventory seeded",
		slog.Int("devices", len(labDevices)),
		slog.Int("objects_created", result.Created),
		slog.Int("objects_existing", result.Existing),
	)
}
