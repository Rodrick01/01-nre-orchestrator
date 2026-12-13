package netbox

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The tests in this file run the client against a local HTTP server that answers like
// NetBox. None of them reaches a real NetBox.

func TestFetchDesiredStateWalksEveryPage(t *testing.T) {
	var requests []*http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r)
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Query().Get("offset") {
		case "0":
			// The first device uses the field name of NetBox 3.6 and later, the second one
			// the older name. The third has no name.
			io.WriteString(w, `{"count": 4, "next": "http://netbox/api/dcim/devices/?offset=3", "results": [
				{"name": "spine1", "role": {"slug": "spine"}},
				{"name": "leaf1", "device_role": {"slug": "leaf"}},
				{"name": null, "role": {"slug": "leaf"}}
			]}`)
		case "3":
			io.WriteString(w, `{"count": 4, "next": null, "results": [
				{"name": "leaf2", "role": {"slug": "leaf"}}
			]}`)
		default:
			t.Errorf("unexpected offset %q", r.URL.Query().Get("offset"))
		}
	}))
	defer server.Close()

	states, err := NewHTTPClient(server.URL+"/", "secret").FetchDesiredState(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var got []string
	for _, state := range states {
		got = append(got, state.Hostname+":"+state.Role)
	}
	if want := "spine1:spine leaf1:leaf leaf2:leaf"; strings.Join(got, " ") != want {
		t.Errorf("got %v, want %q", got, want)
	}

	if len(requests) != 2 {
		t.Fatalf("got %d requests, want 2", len(requests))
	}
	first := requests[0]
	if first.URL.Path != "/api/dcim/devices/" {
		t.Errorf("got path %q", first.URL.Path)
	}
	if roles := first.URL.Query()["role"]; strings.Join(roles, ",") != "spine,leaf" {
		t.Errorf("got roles %v, want spine and leaf", roles)
	}
	if first.Header.Get("Authorization") != "Token secret" {
		t.Error("the token should travel in the Authorization header")
	}
}

func TestFetchDesiredStateReportsTheStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"detail": "Invalid token"}`, http.StatusForbidden)
	}))
	defer server.Close()

	_, err := NewHTTPClient(server.URL, "bad").FetchDesiredState(context.Background())
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "Invalid token") {
		t.Errorf("got %v, want the status and the body of the answer", err)
	}
}

// fakeIPAM answers the lookup with count addresses and records what is created.
type fakeIPAM struct {
	count        int
	createStatus int
	created      []ipAddress
	lookups      []string
}

func (f *fakeIPAM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodGet:
		f.lookups = append(f.lookups, r.URL.Query().Get("address"))
		json.NewEncoder(w).Encode(map[string]any{"count": f.count, "next": nil, "results": []any{}})
	case http.MethodPost:
		var address ipAddress
		json.NewDecoder(r.Body).Decode(&address)
		f.created = append(f.created, address)
		w.WriteHeader(f.createStatus)
		io.WriteString(w, `{"address": ["Enter a valid IPv4 or IPv6 address."]}`)
	}
}

func TestEnsureLoopbackCreatesAMissingAddress(t *testing.T) {
	ipam := &fakeIPAM{count: 0, createStatus: http.StatusCreated}
	server := httptest.NewServer(ipam)
	defer server.Close()

	err := NewHTTPClient(server.URL, "secret").EnsureLoopbackExists(context.Background(), "leaf1", "10.0.0.101/32")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ipam.lookups) != 1 || ipam.lookups[0] != "10.0.0.101/32" {
		t.Errorf("got lookups %v, want one for the address", ipam.lookups)
	}
	if len(ipam.created) != 1 {
		t.Fatalf("got %d addresses created, want 1", len(ipam.created))
	}
	if got := ipam.created[0]; got.Address != "10.0.0.101/32" || got.Status != "active" || !strings.Contains(got.Description, "leaf1") {
		t.Errorf("got %+v", got)
	}
}

func TestEnsureLoopbackLeavesAnExistingAddressAlone(t *testing.T) {
	ipam := &fakeIPAM{count: 1, createStatus: http.StatusCreated}
	server := httptest.NewServer(ipam)
	defer server.Close()

	err := NewHTTPClient(server.URL, "secret").EnsureLoopbackExists(context.Background(), "leaf1", "10.0.0.101/32")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ipam.created) != 0 {
		t.Errorf("got %d addresses created, want none", len(ipam.created))
	}
}

func TestEnsureLoopbackReportsARejectedAddress(t *testing.T) {
	ipam := &fakeIPAM{count: 0, createStatus: http.StatusBadRequest}
	server := httptest.NewServer(ipam)
	defer server.Close()

	err := NewHTTPClient(server.URL, "secret").EnsureLoopbackExists(context.Background(), "leaf1", "not-an-address")
	if err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("got %v, want the 400 from NetBox", err)
	}
}
