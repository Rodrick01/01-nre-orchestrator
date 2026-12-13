// Package config reads the settings of the reconciler from the environment.
package config

import (
	"errors"
	"os"
	"time"
)

const (
	defaultMaxWorkers  = 20
	defaultNodeTimeout = 45 * time.Second
)

// Config holds the settings of the reconciler.
type Config struct {
	NetboxURL   string
	NetboxToken string

	// MaxWorkers is how many nodes are reconciled at the same time.
	MaxWorkers int

	// NodeTimeout bounds the work on one node, so a node that hangs does not hold a
	// worker forever.
	NodeTimeout time.Duration
}

// Load reads NETBOX_URL and NETBOX_TOKEN. Both are required.
func Load() (*Config, error) {
	cfg := &Config{
		NetboxURL:   os.Getenv("NETBOX_URL"),
		NetboxToken: os.Getenv("NETBOX_TOKEN"),
		MaxWorkers:  defaultMaxWorkers,
		NodeTimeout: defaultNodeTimeout,
	}

	if cfg.NetboxURL == "" {
		return nil, errors.New("NETBOX_URL is not set")
	}
	if cfg.NetboxToken == "" {
		return nil, errors.New("NETBOX_TOKEN is not set")
	}
	return cfg, nil
}
