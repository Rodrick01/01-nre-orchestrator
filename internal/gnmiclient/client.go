// Package gnmiclient is a small gNMI client: Get, Set and on-change Subscribe over gRPC
// with TLS, using the openconfig/gnmi protobufs and JSON_IETF values.
//
// A Client reads and subscribes. Only a Writer can change a router, and it is opened with
// its own function, so the code that never writes holds a type that cannot.
//
// It was written for and tested against Nokia SR Linux. Nothing in it is specific to SR
// Linux except the defaults of the configuration.
package gnmiclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// Update is one path and its value. The value is JSON as RFC 7951 writes it: a leaf is a
// string, a number or a boolean, and a subtree is an object.
type Update struct {
	Path  string
	Value json.RawMessage
}

// Notification is one message of a subscription.
type Notification struct {
	// Time is when the router recorded the change.
	Time time.Time

	Updates []Update

	// Deletes lists the paths that no longer exist on the router.
	Deletes []string

	// Sync marks the end of the initial values: every notification after it is a change.
	// A notification with Sync set carries nothing else.
	Sync bool
}

// Client is a gNMI connection to one router that reads and subscribes. It has no way to
// change the router.
type Client struct {
	conn    *grpc.ClientConn
	rpc     gpb.GNMIClient
	address string
}

// Dial prepares a connection to the node named hostname. It does not wait for the
// connection: the first call does, within the deadline of its context.
func Dial(cfg Config, hostname string) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	tlsCfg, err := cfg.tlsConfig()
	if err != nil {
		return nil, err
	}

	address := cfg.Address(hostname)
	target := address
	options := []grpc.DialOption{
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		grpc.WithPerRPCCredentials(basicAuth{username: cfg.Username, password: cfg.Password}),
	}
	if cfg.Dial != nil {
		// The dialer gets the address as it is written: gRPC does not resolve the name.
		target = "passthrough:///" + address
		options = append(options, grpc.WithContextDialer(cfg.Dial))
	}

	conn, err := grpc.NewClient(target, options...)
	if err != nil {
		return nil, fmt.Errorf("preparing the connection to %s: %w", address, err)
	}
	return &Client{conn: conn, rpc: gpb.NewGNMIClient(conn), address: address}, nil
}

// Address returns the host and port the client connects to.
func (c *Client) Address() string { return c.address }

// Close releases the connection.
func (c *Client) Close() error { return c.conn.Close() }

// basicAuth sends the username and the password in the metadata of every call, which is
// how SR Linux authenticates a gRPC client. It refuses to work without TLS.
type basicAuth struct {
	username string
	password string
}

func (a basicAuth) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"username": a.username, "password": a.password}, nil
}

func (basicAuth) RequireTransportSecurity() bool { return true }

// GetConfig reads paths from the configuration of the router and returns the values it
// answers with, in the order of the answer. A path that is valid but not configured gives
// no value and no error.
func (c *Client) GetConfig(ctx context.Context, paths ...string) ([]Update, error) {
	return c.get(ctx, gpb.GetRequest_CONFIG, paths)
}

// GetState reads paths from the read-only state of the router, like GetConfig does from
// the configuration.
func (c *Client) GetState(ctx context.Context, paths ...string) ([]Update, error) {
	return c.get(ctx, gpb.GetRequest_STATE, paths)
}

func (c *Client) get(ctx context.Context, dataType gpb.GetRequest_DataType, paths []string) ([]Update, error) {
	request := &gpb.GetRequest{Type: dataType, Encoding: gpb.Encoding_JSON_IETF}

	for _, path := range paths {
		parsed, err := ParsePath(path)
		if err != nil {
			return nil, err
		}
		request.Path = append(request.Path, parsed)
	}

	response, err := c.rpc.Get(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("gNMI Get on %s: %w", c.address, err)
	}

	var updates []Update
	for _, notification := range response.GetNotification() {
		decoded, err := decodeUpdates(notification)
		if err != nil {
			return nil, fmt.Errorf("gNMI Get on %s: %w", c.address, err)
		}
		updates = append(updates, decoded...)
	}
	return updates, nil
}

// Subscribe opens a stream that reports paths when they change, and calls handle for the
// initial values, for the marker that ends them and for every change after it. It returns
// when ctx is done, when the stream ends or when handle returns an error.
func (c *Client) Subscribe(ctx context.Context, paths []string, handle func(Notification) error) error {
	list := &gpb.SubscriptionList{
		Mode:     gpb.SubscriptionList_STREAM,
		Encoding: gpb.Encoding_JSON_IETF,
	}
	for _, path := range paths {
		parsed, err := ParsePath(path)
		if err != nil {
			return err
		}
		list.Subscription = append(list.Subscription, &gpb.Subscription{
			Path: parsed,
			Mode: gpb.SubscriptionMode_ON_CHANGE,
		})
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stream, err := c.rpc.Subscribe(ctx)
	if err != nil {
		return fmt.Errorf("gNMI Subscribe on %s: %w", c.address, err)
	}
	request := &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: list}}
	if err := stream.Send(request); err != nil {
		return fmt.Errorf("gNMI Subscribe on %s: %w", c.address, err)
	}

	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("gNMI Subscribe on %s: the router closed the stream", c.address)
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("gNMI Subscribe on %s: %w", c.address, err)
		}

		var notification Notification
		switch body := response.GetResponse().(type) {
		case *gpb.SubscribeResponse_SyncResponse:
			notification.Sync = true
		case *gpb.SubscribeResponse_Update:
			updates, err := decodeUpdates(body.Update)
			if err != nil {
				return fmt.Errorf("gNMI Subscribe on %s: %w", c.address, err)
			}
			notification.Time = time.Unix(0, body.Update.GetTimestamp()).UTC()
			notification.Updates = updates
			for _, deleted := range body.Update.GetDelete() {
				notification.Deletes = append(notification.Deletes, fullPath(body.Update.GetPrefix(), deleted))
			}
		default:
			continue
		}

		if err := handle(notification); err != nil {
			return err
		}
	}
}

// decodeUpdates returns the updates of one notification with their full paths.
func decodeUpdates(notification *gpb.Notification) ([]Update, error) {
	updates := make([]Update, 0, len(notification.GetUpdate()))
	for _, update := range notification.GetUpdate() {
		path := fullPath(notification.GetPrefix(), update.GetPath())
		value, err := decodeValue(update.GetVal())
		if err != nil {
			return nil, fmt.Errorf("value of %s: %w", path, err)
		}
		updates = append(updates, Update{Path: path, Value: value})
	}
	return updates, nil
}

// fullPath joins prefix and path and writes the result without module names. SR Linux
// answers with "srl_nokia-interfaces:interface" where the request said "interface"; the
// module is dropped so that an answer can be compared with the path that was asked for.
func fullPath(prefix, path *gpb.Path) string {
	joined := &gpb.Path{}
	for _, elems := range [][]*gpb.PathElem{prefix.GetElem(), path.GetElem()} {
		for _, elem := range elems {
			name := elem.GetName()
			if colon := strings.IndexByte(name, ':'); colon >= 0 {
				name = name[colon+1:]
			}
			joined.Elem = append(joined.Elem, &gpb.PathElem{Name: name, Key: elem.GetKey()})
		}
	}
	return PathString(joined)
}

// decodeValue turns a gNMI value into JSON. With the JSON_IETF encoding a router sends
// JSON already; the scalar types are accepted too.
func decodeValue(value *gpb.TypedValue) (json.RawMessage, error) {
	switch v := value.GetValue().(type) {
	case *gpb.TypedValue_JsonIetfVal:
		return validJSON(v.JsonIetfVal)
	case *gpb.TypedValue_JsonVal:
		return validJSON(v.JsonVal)
	case *gpb.TypedValue_StringVal:
		return json.Marshal(v.StringVal)
	case *gpb.TypedValue_AsciiVal:
		return json.Marshal(v.AsciiVal)
	case *gpb.TypedValue_IntVal:
		return json.Marshal(v.IntVal)
	case *gpb.TypedValue_UintVal:
		return json.Marshal(v.UintVal)
	case *gpb.TypedValue_BoolVal:
		return json.Marshal(v.BoolVal)
	default:
		return nil, fmt.Errorf("unsupported value type %T", value.GetValue())
	}
}

func validJSON(raw []byte) (json.RawMessage, error) {
	if !json.Valid(raw) {
		return nil, errors.New("not valid JSON")
	}
	return json.RawMessage(raw), nil
}
