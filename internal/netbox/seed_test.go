package netbox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeInventory answers like the parts of the NetBox API the seeder uses. It keeps what
// is created, and it refuses a new object that lacks a field NetBox 3.7 requires.
type fakeInventory struct {
	objects  map[string][]map[string]any
	required map[string][]string
	posts    int
}

func newFakeInventory() *fakeInventory {
	return &fakeInventory{
		objects: make(map[string][]map[string]any),
		required: map[string][]string{
			"/api/dcim/sites/":         {"name", "slug"},
			"/api/dcim/manufacturers/": {"name", "slug"},
			"/api/dcim/device-types/":  {"manufacturer", "model", "slug"},
			"/api/dcim/device-roles/":  {"name", "slug"},
			"/api/dcim/devices/":       {"device_type", "role", "site"},
		},
	}
}

func (f *fakeInventory) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	required, known := f.required[r.URL.Path]
	if !known {
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		results := []map[string]any{}
		for _, object := range f.objects[r.URL.Path] {
			if matches(object, r.URL.Query()) {
				results = append(results, object)
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"count": len(results), "next": nil, "results": results})

	case http.MethodPost:
		f.posts++

		var object map[string]any
		json.NewDecoder(r.Body).Decode(&object)

		missing := map[string][]string{}
		for _, field := range required {
			if _, ok := object[field]; !ok {
				missing[field] = []string{"This field is required."}
			}
		}
		if len(missing) > 0 {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(missing)
			return
		}

		object["id"] = len(f.objects[r.URL.Path]) + 1
		f.objects[r.URL.Path] = append(f.objects[r.URL.Path], object)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(object)
	}
}

// matches applies the filters of a list request: slug, name and site_id.
func matches(object map[string]any, query map[string][]string) bool {
	for filter, values := range query {
		field := strings.TrimSuffix(filter, "_id")
		if fmt.Sprint(object[field]) != values[0] {
			return false
		}
	}
	return true
}

func (f *fakeInventory) names(path, field string) string {
	var names []string
	for _, object := range f.objects[path] {
		names = append(names, fmt.Sprint(object[field]))
	}
	return strings.Join(names, " ")
}

var testDevices = []SeedDevice{
	{Name: "spine1", Role: "spine", Manufacturer: "Nokia", Model: "7220 IXR-D3L"},
	{Name: "spine2", Role: "spine", Manufacturer: "Nokia", Model: "7220 IXR-D3L"},
	{Name: "leaf1", Role: "leaf", Manufacturer: "Nokia", Model: "7220 IXR-D2L"},
	{Name: "leaf2", Role: "leaf", Manufacturer: "Nokia", Model: "7220 IXR-D2L"},
}

func TestSeedCreatesWhatADeviceNeeds(t *testing.T) {
	inventory := newFakeInventory()
	server := httptest.NewServer(inventory)
	defer server.Close()

	result, err := NewSeeder(server.URL, "secret").Seed(context.Background(), "Lab", testDevices)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// One site, one manufacturer, two device types, two roles and four devices.
	if result.Created != 10 {
		t.Errorf("got %d objects created, want 10", result.Created)
	}
	if got := inventory.names("/api/dcim/sites/", "slug"); got != "lab" {
		t.Errorf("got sites %q", got)
	}
	if got := inventory.names("/api/dcim/manufacturers/", "slug"); got != "nokia" {
		t.Errorf("got manufacturers %q", got)
	}
	if got := inventory.names("/api/dcim/device-types/", "slug"); got != "7220-ixr-d3l 7220-ixr-d2l" {
		t.Errorf("got device types %q", got)
	}
	// The reconciler filters on these slugs.
	if got := inventory.names("/api/dcim/device-roles/", "slug"); got != "spine leaf" {
		t.Errorf("got roles %q", got)
	}
	if got := inventory.names("/api/dcim/devices/", "name"); got != "spine1 spine2 leaf1 leaf2" {
		t.Errorf("got devices %q", got)
	}

	leaf2 := inventory.objects["/api/dcim/devices/"][3]
	if fmt.Sprint(leaf2["site"], leaf2["device_type"], leaf2["role"]) != "1 2 2" {
		t.Errorf("leaf2 points at site %v, device type %v and role %v, want 1, 2 and 2",
			leaf2["site"], leaf2["device_type"], leaf2["role"])
	}
}

func TestSeedTwiceCreatesNothingNew(t *testing.T) {
	inventory := newFakeInventory()
	server := httptest.NewServer(inventory)
	defer server.Close()
	seeder := NewSeeder(server.URL, "secret")

	if _, err := seeder.Seed(context.Background(), "Lab", testDevices); err != nil {
		t.Fatalf("first run: unexpected error: %v", err)
	}
	posts := inventory.posts

	result, err := seeder.Seed(context.Background(), "Lab", testDevices)
	if err != nil {
		t.Fatalf("second run: unexpected error: %v", err)
	}
	if result.Created != 0 || inventory.posts != posts {
		t.Errorf("the second run created %d objects with %d requests, want none", result.Created, inventory.posts-posts)
	}
	if len(inventory.objects["/api/dcim/devices/"]) != 4 {
		t.Errorf("got %d devices, want 4", len(inventory.objects["/api/dcim/devices/"]))
	}
}

func TestSeedReportsWhatNetBoxRejects(t *testing.T) {
	inventory := newFakeInventory()
	// A field this client does not send: every new device type is refused.
	inventory.required["/api/dcim/device-types/"] = []string{"u_height"}
	server := httptest.NewServer(inventory)
	defer server.Close()

	_, err := NewSeeder(server.URL, "secret").Seed(context.Background(), "Lab", testDevices)
	if err == nil || !strings.Contains(err.Error(), "device type") || !strings.Contains(err.Error(), "u_height") {
		t.Errorf("got %v, want the object and the answer of NetBox", err)
	}
	if len(inventory.objects["/api/dcim/devices/"]) != 0 {
		t.Error("no device should be created without its device type")
	}
}

func TestWaitReadyRetriesUntilNetBoxAnswers(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) < 3 {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"netbox-version": "3.7.8"}`))
	}))
	defer server.Close()

	if err := NewSeeder(server.URL, "secret").WaitReady(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := requests.Load(); got != 3 {
		t.Errorf("got %d requests, want 3", got)
	}
}

func TestWaitReadyDoesNotRetryARejectedToken(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, `{"detail": "Invalid token"}`, http.StatusForbidden)
	}))
	defer server.Close()

	err := NewSeeder(server.URL, "bad").WaitReady(context.Background(), time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("got %v, want the 403", err)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("got %d requests, want 1", got)
	}
}

func TestWaitReadyGivesUpWithTheContext(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "starting", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := NewSeeder(server.URL, "secret").WaitReady(ctx, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "NetBox did not answer") {
		t.Errorf("got %v, want an error that says NetBox did not answer", err)
	}
}

func TestSlugify(t *testing.T) {
	tests := map[string]string{
		"Lab":          "lab",
		"7220 IXR-D3L": "7220-ixr-d3l",
		"  Nokia  ":    "nokia",
		"a__b":         "a-b",
		"spine":        "spine",
	}
	for name, want := range tests {
		if got := slugify(name); got != want {
			t.Errorf("slugify(%q) = %q, want %q", name, got, want)
		}
	}
}
