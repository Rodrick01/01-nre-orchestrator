// Package netbox reads the inventory of the fabric from NetBox and records addresses in
// it.
package netbox

import "context"

// DeviceState is what the reconciler wants one node to look like. NetBox provides the
// hostname and the role; the ASN and the loopback are filled in by the reconciler.
type DeviceState struct {
	Hostname string
	Role     string
	ASN      uint32
	Loopback string // CIDR notation, as in "10.0.0.11/32"
}

// Client is what the reconciler needs from NetBox.
type Client interface {
	// FetchDesiredState returns the spines and the leaves in the inventory.
	FetchDesiredState(ctx context.Context) ([]*DeviceState, error)

	// EnsureLoopbackExists records address for hostname, unless NetBox already has it.
	EnsureLoopbackExists(ctx context.Context, hostname, address string) error
}
