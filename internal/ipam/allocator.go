// Package ipam derives the BGP ASN and the loopback of a node from its hostname.
package ipam

import (
	"fmt"
	"regexp"
	"strconv"
)

// Numbering plan of the fabric. Spines share one ASN, so a route learned from a spine is
// never accepted by another spine. Each leaf has its own ASN.
const (
	spineASN       uint32 = 65000
	leafBaseASN    uint32 = 65100
	loopbackPrefix        = "10.0.0."

	// Spines take 10.0.0.10 to 10.0.0.99 and leaves 10.0.0.100 to 10.0.0.254.
	spineOffset = 10
	leafOffset  = 100
	maxSpineID  = 89
	maxLeafID   = 154
)

var hostnamePattern = regexp.MustCompile(`^(spine|leaf)(\d+)$`)

// NetworkAttributes is what the plan assigns to one node.
type NetworkAttributes struct {
	Role     string
	ID       int
	ASN      uint32
	Loopback string
}

// DeterministicAllocate returns the ASN and the loopback of the node named hostname. The
// name must be "spine" or "leaf" followed by a number that fits the plan.
func DeterministicAllocate(hostname string) (*NetworkAttributes, error) {
	matches := hostnamePattern.FindStringSubmatch(hostname)
	if matches == nil {
		return nil, fmt.Errorf("hostname %q does not look like spine1 or leaf2", hostname)
	}

	role := matches[1]
	id, err := strconv.Atoi(matches[2])
	if err != nil {
		return nil, fmt.Errorf("hostname %q: %w", hostname, err)
	}

	attrs := &NetworkAttributes{Role: role, ID: id}
	switch role {
	case "spine":
		if id > maxSpineID {
			return nil, fmt.Errorf("hostname %q: the plan has room for spines 0 to %d", hostname, maxSpineID)
		}
		attrs.ASN = spineASN
		attrs.Loopback = fmt.Sprintf("%s%d/32", loopbackPrefix, spineOffset+id)
	case "leaf":
		if id > maxLeafID {
			return nil, fmt.Errorf("hostname %q: the plan has room for leaves 0 to %d", hostname, maxLeafID)
		}
		attrs.ASN = leafBaseASN + uint32(id)
		attrs.Loopback = fmt.Sprintf("%s%d/32", loopbackPrefix, leafOffset+id)
	}
	return attrs, nil
}
