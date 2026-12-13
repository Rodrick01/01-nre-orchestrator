package netbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SeedDevice is one device of the lab inventory. NetBox refuses a device without a site,
// a device type and a role, and a device type without a manufacturer, so each of those is
// created first.
type SeedDevice struct {
	Name         string
	Role         string // also the slug of the role: the reconciler filters on it
	Manufacturer string
	Model        string
}

// SeedResult counts what a seeding run did.
type SeedResult struct {
	Created  int
	Existing int
}

// Seeder creates the objects of a lab inventory in NetBox.
type Seeder struct {
	client *httpClient
}

// NewSeeder returns a Seeder for the NetBox at baseURL.
func NewSeeder(baseURL, token string) *Seeder {
	return &Seeder{client: newHTTPClient(baseURL, token)}
}

// WaitReady asks NetBox for its status every interval until it answers or ctx is done.
// NetBox applies its database migrations on the first start, which takes minutes. A
// rejected token is returned at once: waiting does not fix it.
func (s *Seeder) WaitReady(ctx context.Context, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		var status json.RawMessage
		err := s.client.get(ctx, "/api/status/", nil, &status)
		if err == nil {
			return nil
		}

		var statusErr *StatusError
		if errors.As(err, &statusErr) && (statusErr.Code == http.StatusUnauthorized || statusErr.Code == http.StatusForbidden) {
			return err
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("NetBox did not answer: %w", err)
		case <-ticker.C:
		}
	}
}

// Seed makes sure the site named site and every device in devices exist, with the
// manufacturers, device types and roles they need. An object that is already there is
// left as it is, so running it again creates nothing.
func (s *Seeder) Seed(ctx context.Context, site string, devices []SeedDevice) (SeedResult, error) {
	var result SeedResult

	siteID, err := s.ensure(ctx, &result, "/api/dcim/sites/",
		url.Values{"slug": {slugify(site)}},
		map[string]any{"name": site, "slug": slugify(site)})
	if err != nil {
		return result, fmt.Errorf("site %s: %w", site, err)
	}

	for _, device := range devices {
		manufacturerID, err := s.ensure(ctx, &result, "/api/dcim/manufacturers/",
			url.Values{"slug": {slugify(device.Manufacturer)}},
			map[string]any{"name": device.Manufacturer, "slug": slugify(device.Manufacturer)})
		if err != nil {
			return result, fmt.Errorf("manufacturer %s: %w", device.Manufacturer, err)
		}

		typeID, err := s.ensure(ctx, &result, "/api/dcim/device-types/",
			url.Values{"slug": {slugify(device.Model)}},
			map[string]any{"manufacturer": manufacturerID, "model": device.Model, "slug": slugify(device.Model)})
		if err != nil {
			return result, fmt.Errorf("device type %s: %w", device.Model, err)
		}

		roleID, err := s.ensure(ctx, &result, "/api/dcim/device-roles/",
			url.Values{"slug": {slugify(device.Role)}},
			map[string]any{"name": device.Role, "slug": slugify(device.Role)})
		if err != nil {
			return result, fmt.Errorf("role %s: %w", device.Role, err)
		}

		_, err = s.ensure(ctx, &result, "/api/dcim/devices/",
			url.Values{"name": {device.Name}, "site_id": {fmt.Sprint(siteID)}},
			map[string]any{"name": device.Name, "site": siteID, "device_type": typeID, "role": roleID})
		if err != nil {
			return result, fmt.Errorf("device %s: %w", device.Name, err)
		}
	}
	return result, nil
}

// object is the part of any NetBox object that the seeder uses.
type object struct {
	ID int `json:"id"`
}

// ensure returns the ID of the object that lookup finds under path, and creates it from
// body when NetBox has none.
func (s *Seeder) ensure(ctx context.Context, result *SeedResult, path string, lookup url.Values, body map[string]any) (int, error) {
	var found page[object]
	if err := s.client.get(ctx, path, lookup, &found); err != nil {
		return 0, fmt.Errorf("looking it up: %w", err)
	}
	if len(found.Results) > 0 {
		result.Existing++
		return found.Results[0].ID, nil
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return 0, fmt.Errorf("encoding it: %w", err)
	}
	req, err := s.client.newRequest(ctx, http.MethodPost, path, nil, bytes.NewReader(encoded))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("creating it: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return 0, fmt.Errorf("creating it: %w", statusError(resp))
	}

	var created object
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		return 0, fmt.Errorf("decoding the new object: %w", err)
	}
	result.Created++
	return created.ID, nil
}

// slugify writes name the way NetBox expects a slug: lower case letters, digits and
// hyphens.
func slugify(name string) string {
	var b strings.Builder
	pendingHyphen := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			if pendingHyphen && b.Len() > 0 {
				b.WriteByte('-')
			}
			pendingHyphen = false
			b.WriteRune(r)
		default:
			pendingHyphen = true
		}
	}
	return b.String()
}
