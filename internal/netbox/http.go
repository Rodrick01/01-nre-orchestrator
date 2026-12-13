package netbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// pageSize is how many devices are asked for in one request.
	pageSize = 100

	// maxErrorBody caps how much of an error response is kept for the error message.
	maxErrorBody = 512
)

// httpClient talks to the NetBox REST API.
type httpClient struct {
	baseURL string
	token   string
	client  *http.Client
}

// NewHTTPClient returns a Client for the NetBox at baseURL.
func NewHTTPClient(baseURL, token string) Client {
	return newHTTPClient(baseURL, token)
}

func newHTTPClient(baseURL, token string) *httpClient {
	return &httpClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		client:  &http.Client{Timeout: 10 * time.Second},
	}
}

// roleRef is how NetBox nests a role inside a device.
type roleRef struct {
	Slug string `json:"slug"`
}

// device is the part of a NetBox device that the reconciler uses. NetBox renamed
// "device_role" to "role" in 3.6 and dropped the old name in 4.0: both are read.
type device struct {
	Name       string  `json:"name"`
	Role       roleRef `json:"role"`
	DeviceRole roleRef `json:"device_role"`
}

func (d device) roleSlug() string {
	if d.Role.Slug != "" {
		return d.Role.Slug
	}
	return d.DeviceRole.Slug
}

// page is the envelope NetBox wraps every list in.
type page[T any] struct {
	Count   int     `json:"count"`
	Next    *string `json:"next"`
	Results []T     `json:"results"`
}

// fabricRoles are the slugs of the device roles the reconciler works on.
var fabricRoles = []string{"spine", "leaf"}

// role is the part of a NetBox device role that the client uses.
type role struct {
	ID int `json:"id"`
}

// FetchDesiredState implements Client. It asks NetBox for the spines and the leaves and
// walks every page of the answer.
//
// NetBox answers HTTP 400 to a device filter that names a role it does not have, which is
// the case of an inventory without leaves, or of an empty one. So the roles are looked up
// first and the devices are asked for by the roles that exist.
func (hc *httpClient) FetchDesiredState(ctx context.Context) ([]*DeviceState, error) {
	var roles page[role]
	if err := hc.get(ctx, "/api/dcim/device-roles/", url.Values{"slug": fabricRoles}, &roles); err != nil {
		return nil, fmt.Errorf("listing roles: %w", err)
	}
	if len(roles.Results) == 0 {
		return nil, nil
	}
	roleIDs := make([]string, 0, len(roles.Results))
	for _, r := range roles.Results {
		roleIDs = append(roleIDs, strconv.Itoa(r.ID))
	}

	var states []*DeviceState

	for offset := 0; ; {
		query := url.Values{
			"role_id": roleIDs,
			"limit":   {strconv.Itoa(pageSize)},
			"offset":  {strconv.Itoa(offset)},
		}

		var devices page[device]
		if err := hc.get(ctx, "/api/dcim/devices/", query, &devices); err != nil {
			return nil, fmt.Errorf("listing devices: %w", err)
		}

		for _, d := range devices.Results {
			// NetBox allows devices without a name: there is nothing to reconcile in one.
			if d.Name == "" {
				continue
			}
			states = append(states, &DeviceState{Hostname: d.Name, Role: d.roleSlug()})
		}

		if devices.Next == nil || len(devices.Results) == 0 {
			return states, nil
		}
		offset += len(devices.Results)
	}
}

// ipAddress is the body of a new IP address.
type ipAddress struct {
	Address     string `json:"address"`
	Status      string `json:"status"`
	Description string `json:"description"`
}

// EnsureLoopbackExists implements Client. NetBox accepts duplicate addresses by default,
// so it looks the address up first and creates it only when it is missing.
func (hc *httpClient) EnsureLoopbackExists(ctx context.Context, hostname, address string) error {
	var existing page[json.RawMessage]
	if err := hc.get(ctx, "/api/ipam/ip-addresses/", url.Values{"address": {address}}, &existing); err != nil {
		return fmt.Errorf("looking up %s: %w", address, err)
	}
	if existing.Count > 0 {
		return nil
	}

	body, err := json.Marshal(ipAddress{
		Address:     address,
		Status:      "active",
		Description: "Loopback of " + hostname,
	})
	if err != nil {
		return fmt.Errorf("encoding %s: %w", address, err)
	}

	req, err := hc.newRequest(ctx, http.MethodPost, "/api/ipam/ip-addresses/", nil, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := hc.client.Do(req)
	if err != nil {
		return fmt.Errorf("creating %s: %w", address, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("creating %s: %w", address, statusError(resp))
	}
	return nil
}

// get sends a GET request and decodes the JSON answer into out.
func (hc *httpClient) get(ctx context.Context, path string, query url.Values, out any) error {
	req, err := hc.newRequest(ctx, http.MethodGet, path, query, nil)
	if err != nil {
		return err
	}

	resp, err := hc.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return statusError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decoding the response: %w", err)
	}
	return nil
}

func (hc *httpClient) newRequest(ctx context.Context, method, path string, query url.Values, body io.Reader) (*http.Request, error) {
	target := hc.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, fmt.Errorf("building the request: %w", err)
	}
	req.Header.Set("Authorization", "Token "+hc.token)
	req.Header.Set("Accept", "application/json")
	return req, nil
}

// StatusError is an answer from NetBox with a status the client did not expect.
type StatusError struct {
	Code int
	Body string // the start of the response body
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("NetBox answered HTTP %d: %s", e.Code, e.Body)
}

// statusError describes an unexpected status, with the start of the response body.
func statusError(resp *http.Response) error {
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	return &StatusError{Code: resp.StatusCode, Body: strings.TrimSpace(string(snippet))}
}
