package gnmiclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient/gnmitest"
)

// The tests in this file run the client against a gNMI server in the same process, with
// TLS and the credential check on. None of them reaches a router.

const (
	ipv4AdminState = "/interface[name=system0]/subinterface[index=0]/ipv4/admin-state"
	addressList    = "/interface[name=system0]/subinterface[index=0]/ipv4/address"
	asn            = "/network-instance[name=default]/protocols/bgp/autonomous-system"
	sessionStates  = "/network-instance[name=default]/protocols/bgp/neighbor[peer-address=*]/session-state"
)

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func dial(t *testing.T, cfg gnmiclient.Config) *gnmiclient.Client {
	t.Helper()
	client, err := gnmiclient.Dial(cfg, "spine1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func dialWriter(t *testing.T, cfg gnmiclient.Config) *gnmiclient.Writer {
	t.Helper()
	writer, err := gnmiclient.DialWriter(cfg, "spine1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	return writer
}

func TestGetConfig(t *testing.T) {
	server := gnmitest.Start(t)
	server.SetConfig(ipv4AdminState, "enable")
	server.SetConfig(addressList+"[ip-prefix=10.0.0.11/32]", struct{}{})
	server.SetConfig(asn, 65000)
	client := dial(t, server.ClientConfig())

	// The last path is valid and not configured: the router answers it with nothing.
	updates, err := client.GetConfig(testContext(t), ipv4AdminState, addressList, asn,
		"/network-instance[name=default]/protocols/bgp/router-id")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// The server answers with module names in the paths, as SR Linux does. The client
	// drops them. The list comes back under its parent.
	want := []gnmiclient.Update{
		{Path: ipv4AdminState, Value: json.RawMessage(`"enable"`)},
		{Path: "/interface[name=system0]/subinterface[index=0]/ipv4", Value: json.RawMessage(`{"address":[{"ip-prefix":"10.0.0.11/32"}]}`)},
		{Path: asn, Value: json.RawMessage(`65000`)},
	}
	if len(updates) != len(want) {
		t.Fatalf("got %d updates, want %d: %+v", len(updates), len(want), updates)
	}
	for i := range want {
		if updates[i].Path != want[i].Path || string(updates[i].Value) != string(want[i].Value) {
			t.Errorf("update %d: got %s = %s, want %s = %s", i, updates[i].Path, updates[i].Value, want[i].Path, want[i].Value)
		}
	}
	if got := client.Address(); got != "spine1.gnmitest:57400" {
		t.Errorf("got address %q, want the template with the hostname in it", got)
	}
}

func TestGetStateReadsTheStateAndNotTheConfiguration(t *testing.T) {
	const sessionState = "/network-instance[name=default]/protocols/bgp/neighbor[peer-address=192.168.11.1]/session-state"

	server := gnmitest.Start(t)
	server.SetConfig(asn, 65000)
	server.SetState(sessionState, "established")
	client := dial(t, server.ClientConfig())

	updates, err := client.GetState(testContext(t), sessionState, asn)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(updates) != 1 || updates[0].Path != sessionState || string(updates[0].Value) != `"established"` {
		t.Errorf("got %+v, want the session state only", updates)
	}
}

func TestSetDeletesAndUpdatesInOneRequest(t *testing.T) {
	server := gnmitest.Start(t)
	server.SetConfig(addressList+"[ip-prefix=10.0.0.99/32]", struct{}{})
	writer := dialWriter(t, server.ClientConfig())

	err := writer.Set(testContext(t),
		[]string{addressList + "[ip-prefix=10.0.0.99/32]"},
		[]gnmiclient.Update{
			{Path: addressList + "[ip-prefix=10.0.0.11/32]", Value: json.RawMessage(`{}`)},
			{Path: asn, Value: json.RawMessage(`65000`)},
		})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	sets := server.Sets()
	if len(sets) != 1 {
		t.Fatalf("got %d Set requests, want 1", len(sets))
	}
	if len(sets[0].GetDelete()) != 1 || len(sets[0].GetUpdate()) != 2 || len(sets[0].GetReplace()) != 0 {
		t.Errorf("got %d deletes, %d updates and %d replaces", len(sets[0].GetDelete()), len(sets[0].GetUpdate()), len(sets[0].GetReplace()))
	}
	if got := sets[0].GetUpdate()[1].GetVal().GetJsonIetfVal(); string(got) != "65000" {
		t.Errorf("got value %q, want it sent as JSON_IETF", got)
	}

	config := server.Config()
	if len(config) != 2 || config[addressList+"[ip-prefix=10.0.0.11/32]"] != "{}" || config[asn] != "65000" {
		t.Errorf("got configuration %v", config)
	}
}

func TestSetReturnsTheErrorOfARejectedCommit(t *testing.T) {
	server := gnmitest.Start(t)
	server.RejectSets(func(map[string]json.RawMessage) error {
		return errors.New("one of the address families must be enabled")
	})
	writer := dialWriter(t, server.ClientConfig())

	err := writer.Set(testContext(t), nil, []gnmiclient.Update{{Path: asn, Value: json.RawMessage(`65000`)}})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "address families") {
		t.Errorf("got %v, want the reason the router gave", err)
	}
	if len(server.Config()) != 0 {
		t.Errorf("a rejected Set should change nothing, got %v", server.Config())
	}
}

func TestSetRejectsAValueThatIsNotJSON(t *testing.T) {
	server := gnmitest.Start(t)
	writer := dialWriter(t, server.ClientConfig())

	err := writer.Set(testContext(t), nil, []gnmiclient.Update{{Path: asn, Value: json.RawMessage(`enable`)}})
	if err == nil {
		t.Error("expected an error")
	}
	if len(server.Sets()) != 0 {
		t.Error("nothing should be sent")
	}
}

func TestAWrongPasswordIsRefused(t *testing.T) {
	server := gnmitest.Start(t)
	cfg := server.ClientConfig()
	cfg.Password = "not-the-password"
	client := dial(t, cfg)

	_, err := client.GetConfig(testContext(t), asn)
	if status.Code(err) != codes.Unauthenticated {
		t.Errorf("got %v, want Unauthenticated", err)
	}
}

func TestTheCertificateOfTheRouterIsVerified(t *testing.T) {
	server := gnmitest.Start(t)
	other := gnmitest.Start(t)

	t.Run("signed by the CA in the file", func(t *testing.T) {
		client := dial(t, server.ClientConfig())
		if _, err := client.GetConfig(testContext(t), asn); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	})

	t.Run("signed by another CA", func(t *testing.T) {
		cfg := server.ClientConfig()
		cfg.CAFile = other.ClientConfig().CAFile
		client := dial(t, cfg)

		_, err := client.GetConfig(testContext(t), asn)
		if err == nil || !strings.Contains(err.Error(), "certificate") {
			t.Errorf("got %v, want a certificate error", err)
		}
	})

	t.Run("name that the certificate does not cover", func(t *testing.T) {
		cfg := server.ClientConfig()
		cfg.AddressTemplate = "{hostname}.elsewhere:57400"
		client := dial(t, cfg)

		_, err := client.GetConfig(testContext(t), asn)
		if err == nil || !strings.Contains(err.Error(), "certificate") {
			t.Errorf("got %v, want a certificate error", err)
		}
	})

	t.Run("not verified when the flag is set", func(t *testing.T) {
		cfg := server.ClientConfig()
		cfg.CAFile = ""
		cfg.SkipVerify = true
		client := dial(t, cfg)

		if _, err := client.GetConfig(testContext(t), asn); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	})
}

func TestDialReportsAConfigurationThatCannotWork(t *testing.T) {
	server := gnmitest.Start(t)

	cfg := server.ClientConfig()
	cfg.Password = ""
	if _, err := gnmiclient.Dial(cfg, "spine1"); err == nil {
		t.Error("expected an error for a missing password")
	}

	cfg = server.ClientConfig()
	cfg.CAFile = filepath.Join(t.TempDir(), "missing.pem")
	if _, err := gnmiclient.Dial(cfg, "spine1"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v, want the missing CA file", err)
	}
	if _, err := gnmiclient.DialWriter(cfg, "spine1"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v from DialWriter, want the missing CA file", err)
	}
}

func TestSubscribe(t *testing.T) {
	const (
		neighbor     = "/network-instance[name=default]/protocols/bgp/neighbor[peer-address=192.168.11.1]"
		sessionState = neighbor + "/session-state"
	)

	server := gnmitest.Start(t)
	server.SetState(sessionState, "established")
	// A leaf outside the subscription must not be reported.
	server.SetState("/system/name/host-name", "spine1")
	client := dial(t, server.ClientConfig())

	ctx, cancel := context.WithCancel(testContext(t))
	defer cancel()

	var received []gnmiclient.Notification
	stop := errors.New("seen enough")
	err := client.Subscribe(ctx, []string{sessionStates}, func(notification gnmiclient.Notification) error {
		received = append(received, notification)
		switch len(received) {
		case 2:
			// The initial value and the marker have arrived: change the state.
			server.SetState(sessionState, "idle")
		case 3:
			server.DeleteState(neighbor)
		case 4:
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) {
		t.Fatalf("got %v, want the error of the handler", err)
	}

	// SR Linux reports the leaf under the path of the neighbor, as an object.
	if got := received[0]; len(got.Updates) != 1 || got.Updates[0].Path != neighbor || string(got.Updates[0].Value) != `{"session-state":"established"}` {
		t.Errorf("initial value: got %+v", got)
	}
	if got := received[0]; got.Time.IsZero() || time.Since(got.Time) > time.Minute {
		t.Errorf("got time %v, want the time of the notification", got.Time)
	}
	if got := received[1]; !got.Sync || len(got.Updates) != 0 {
		t.Errorf("got %+v, want the marker that ends the initial values", got)
	}
	if got := received[2]; len(got.Updates) != 1 || string(got.Updates[0].Value) != `{"session-state":"idle"}` {
		t.Errorf("change: got %+v", got)
	}
	if got := received[3]; len(got.Deletes) != 1 || got.Deletes[0] != neighbor {
		t.Errorf("delete: got %+v", got)
	}
}

func TestSubscribeStopsWithTheContext(t *testing.T) {
	server := gnmitest.Start(t)
	client := dial(t, server.ClientConfig())

	ctx, cancel := context.WithCancel(testContext(t))
	err := client.Subscribe(ctx, []string{sessionStates}, func(notification gnmiclient.Notification) error {
		if notification.Sync {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want context.Canceled", err)
	}
}

func TestSubscribeReturnsWhenTheRouterEndsTheStream(t *testing.T) {
	server := gnmitest.Start(t)
	client := dial(t, server.ClientConfig())

	err := client.Subscribe(testContext(t), []string{sessionStates}, func(notification gnmiclient.Notification) error {
		if notification.Sync {
			server.DropSubscribers()
		}
		return nil
	})
	if status.Code(err) != codes.Unavailable {
		t.Errorf("got %v, want Unavailable", err)
	}
}
