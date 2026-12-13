package fabric

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"sort"

	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
	"github.com/Rodrick01/01-nre-orchestrator/internal/netbox"
)

// Paths of the SR Linux data model that the reconciler reads and writes. They were taken
// from the YANG modules Nokia publishes for release 26.7 and checked against a router.
//
// system0 is the system loopback of SR Linux. The interface, its subinterface, the
// network instance and BGP are enabled by default once they exist, so only the leaves
// whose default is not the wanted value are written.
const (
	ipv4Path          = "/interface[name=system0]/subinterface[index=0]/ipv4"
	ipv4AdminPath     = ipv4Path + "/admin-state"
	addressListPath   = ipv4Path + "/address"
	bindingPath       = "/network-instance[name=default]/interface[name=system0.0]"
	bgpPath           = "/network-instance[name=default]/protocols/bgp"
	asnPath           = bgpPath + "/autonomous-system"
	routerIDPath      = bgpPath + "/router-id"
	ipv4UnicastPath   = bgpPath + "/afi-safi[afi-safi-name=ipv4-unicast]/admin-state"
	adminStateEnabled = "enable"
)

// readPaths is what the reconciler asks a router for before it decides what to write.
var readPaths = []string{ipv4AdminPath, addressListPath, bindingPath, asnPath, routerIDPath, ipv4UnicastPath}

// desired is what one router must have configured.
type desired struct {
	loopback netip.Prefix
	asn      uint32
}

// desiredFor checks the state the reconciler worked out for a node.
func desiredFor(state *netbox.DeviceState) (desired, error) {
	loopback, err := netip.ParsePrefix(state.Loopback)
	if err != nil {
		return desired{}, fmt.Errorf("loopback %q: %w", state.Loopback, err)
	}
	if !loopback.Addr().Is4() || loopback.Bits() != 32 {
		return desired{}, fmt.Errorf("loopback %q is not an IPv4 /32", state.Loopback)
	}
	if state.ASN == 0 {
		return desired{}, fmt.Errorf("no ASN for %s", state.Hostname)
	}
	return desired{loopback: loopback, asn: state.ASN}, nil
}

// addressPath is the list entry of one address of the loopback.
func addressPath(prefix string) string {
	return fmt.Sprintf("%s[ip-prefix=%s]", addressListPath, prefix)
}

// leaves returns the scalar leaves the router must have, with their values. The router
// ID is the address of the loopback. SR Linux refuses a BGP instance without an address
// family, so IPv4 unicast is enabled.
func (d desired) leaves() []gnmiclient.Update {
	return []gnmiclient.Update{
		{Path: ipv4AdminPath, Value: jsonValue(adminStateEnabled)},
		{Path: asnPath, Value: jsonValue(d.asn)},
		{Path: routerIDPath, Value: jsonValue(d.loopback.Addr().String())},
		{Path: ipv4UnicastPath, Value: jsonValue(adminStateEnabled)},
	}
}

// plan compares what the router has, as GetConfig returned it for readPaths, with what it
// must have. It returns the paths to delete and the values to write. Both are empty when
// the router is already as wanted.
func plan(want desired, current []gnmiclient.Update) (deletes []string, updates []gnmiclient.Update, err error) {
	have := make(map[string]json.RawMessage, len(current))
	for _, update := range current {
		have[update.Path] = update.Value
	}

	for _, leaf := range want.leaves() {
		same, err := sameJSON(have[leaf.Path], leaf.Value)
		if err != nil {
			return nil, nil, fmt.Errorf("value of %s: %w", leaf.Path, err)
		}
		if !same {
			updates = append(updates, leaf)
		}
	}

	// SR Linux answers a list with its parent: the addresses come under the ipv4 container.
	addresses, err := configuredAddresses(have[ipv4Path])
	if err != nil {
		return nil, nil, fmt.Errorf("addresses of the loopback: %w", err)
	}
	wanted := want.loopback.String()
	found := false
	for _, address := range addresses {
		if address == wanted {
			found = true
			continue
		}
		// An address that is not in the plan is removed: the loopback has one address.
		deletes = append(deletes, addressPath(address))
	}
	if !found {
		updates = append(updates, gnmiclient.Update{Path: addressPath(wanted), Value: emptyObject})
	}

	// A list entry that exists is answered with an object, and one that does not with
	// nothing at all.
	if _, bound := have[bindingPath]; !bound {
		updates = append(updates, gnmiclient.Update{Path: bindingPath, Value: emptyObject})
	}

	sort.Strings(deletes)
	return deletes, updates, nil
}

// emptyObject creates a list entry that has no leaf besides its key.
var emptyObject = json.RawMessage(`{}`)

// configuredAddresses reads the prefixes out of the ipv4 container of the subinterface.
func configuredAddresses(ipv4 json.RawMessage) ([]string, error) {
	if ipv4 == nil {
		return nil, nil
	}

	var container struct {
		Address []struct {
			Prefix string `json:"ip-prefix"`
		} `json:"address"`
	}
	if err := json.Unmarshal(ipv4, &container); err != nil {
		return nil, err
	}

	addresses := make([]string, 0, len(container.Address))
	for _, address := range container.Address {
		addresses = append(addresses, address.Prefix)
	}
	return addresses, nil
}

// sameJSON reports whether got holds the value of want. A leaf that is not configured has
// no value and is never the same.
func sameJSON(got, want json.RawMessage) (bool, error) {
	if got == nil {
		return false, nil
	}

	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		return false, err
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		return false, err
	}
	// A number decodes to a float64, which holds every 32-bit ASN exactly.
	return reflect.DeepEqual(gotValue, wantValue), nil
}

func jsonValue(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		// The callers pass strings and integers only.
		panic(fmt.Sprintf("fabric: encoding %v: %v", value, err))
	}
	return encoded
}
