package ipam

import (
	"net/netip"
	"testing"
)

func TestDeterministicAllocate(t *testing.T) {
	tests := []struct {
		hostname string
		role     string
		id       int
		asn      uint32
		loopback string
	}{
		{"spine1", "spine", 1, 65000, "10.0.0.11/32"},
		{"spine2", "spine", 2, 65000, "10.0.0.12/32"},
		{"spine89", "spine", 89, 65000, "10.0.0.99/32"},
		{"leaf1", "leaf", 1, 65101, "10.0.0.101/32"},
		{"leaf12", "leaf", 12, 65112, "10.0.0.112/32"},
		{"leaf154", "leaf", 154, 65254, "10.0.0.254/32"},
	}

	for _, tt := range tests {
		t.Run(tt.hostname, func(t *testing.T) {
			got, err := DeterministicAllocate(tt.hostname)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Role != tt.role || got.ID != tt.id || got.ASN != tt.asn || got.Loopback != tt.loopback {
				t.Errorf("got %+v, want role=%s id=%d asn=%d loopback=%s",
					*got, tt.role, tt.id, tt.asn, tt.loopback)
			}
			if _, err := netip.ParsePrefix(got.Loopback); err != nil {
				t.Errorf("the loopback %q is not a valid prefix: %v", got.Loopback, err)
			}
		})
	}
}

func TestDeterministicAllocateRejectsUnknownNames(t *testing.T) {
	for _, hostname := range []string{"", "spine", "leaf-1", "core1", "Spine1", "leaf1a"} {
		t.Run(hostname, func(t *testing.T) {
			if _, err := DeterministicAllocate(hostname); err == nil {
				t.Errorf("expected an error for %q", hostname)
			}
		})
	}
}

func TestDeterministicAllocateRejectsNumbersOutsideThePlan(t *testing.T) {
	// leaf156 used to get 10.0.0.256, which is not an address.
	for _, hostname := range []string{"spine90", "leaf155", "leaf156", "leaf99999999999999999999"} {
		t.Run(hostname, func(t *testing.T) {
			if got, err := DeterministicAllocate(hostname); err == nil {
				t.Errorf("expected an error for %q, got %+v", hostname, *got)
			}
		})
	}
}

func TestSpinesShareAnASNAndLeavesDoNot(t *testing.T) {
	spine1, _ := DeterministicAllocate("spine1")
	spine2, _ := DeterministicAllocate("spine2")
	leaf1, _ := DeterministicAllocate("leaf1")
	leaf2, _ := DeterministicAllocate("leaf2")

	if spine1.ASN != spine2.ASN {
		t.Errorf("spines should share an ASN, got %d and %d", spine1.ASN, spine2.ASN)
	}
	if leaf1.ASN == leaf2.ASN {
		t.Errorf("leaves should have different ASNs, both got %d", leaf1.ASN)
	}
	if spine1.Loopback == spine2.Loopback || leaf1.Loopback == leaf2.Loopback {
		t.Error("two nodes got the same loopback")
	}
}
