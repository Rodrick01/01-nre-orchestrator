// Package gnmitest runs a gNMI server inside a test process. It stands in for one router:
// it speaks TLS, checks the username and the password, keeps a configuration that Get
// reads and Set writes, and streams state changes to subscribers.
//
// Its answers have the shapes SR Linux 26.7 was seen to use, which the comments below
// describe. It is not a model of SR Linux: it knows nothing about YANG.
package gnmitest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
)

const (
	// Username and Password are the only credentials the server accepts.
	Username = "test-user"
	Password = "test-password"

	// domain is where the names of the test routers live. The certificate of the server is
	// valid for every name in it.
	domain = "gnmitest"
)

// modules maps a path element to the YANG module SR Linux puts in front of it.
var modules = map[string]string{
	"interface":        "srl_nokia-interfaces",
	"network-instance": "srl_nokia-network-instance",
	"bgp":              "srl_nokia-bgp",
	"system":           "srl_nokia-system",
}

// Server is a gNMI server for tests.
type Server struct {
	gpb.UnimplementedGNMIServer

	listener *bufconn.Listener
	caFile   string

	mu          sync.Mutex
	config      map[string]json.RawMessage
	state       map[string]json.RawMessage
	gets        int
	sets        []*gpb.SetRequest
	validate    func(config map[string]json.RawMessage) error
	subscribers map[*subscriber]struct{}
}

// subscriber is one open Subscribe stream.
type subscriber struct {
	paths   []*gpb.Path
	updates chan *gpb.SubscribeResponse
	dropped chan struct{} // closed by DropSubscribers
	done    chan struct{} // closed when the stream ends
}

// Start runs a server until the test ends.
func Start(t testing.TB) *Server {
	t.Helper()

	s := &Server{
		listener:    bufconn.Listen(1 << 20),
		config:      make(map[string]json.RawMessage),
		state:       make(map[string]json.RawMessage),
		subscribers: make(map[*subscriber]struct{}),
	}

	certificate, caPEM := newCertificates(t)
	s.caFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(s.caFile, caPEM, 0o600); err != nil {
		t.Fatalf("writing the CA: %v", err)
	}

	server := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})),
		grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			if err := authenticate(ctx); err != nil {
				return nil, err
			}
			return handler(ctx, req)
		}),
		grpc.StreamInterceptor(func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
			if err := authenticate(stream.Context()); err != nil {
				return err
			}
			return handler(srv, stream)
		}),
	)
	gpb.RegisterGNMIServer(server, s)

	go func() { _ = server.Serve(s.listener) }()
	t.Cleanup(server.Stop)
	return s
}

// ClientConfig returns the settings a client needs to reach the server. Every hostname
// leads to this server, and the certificate is valid for all of them.
func (s *Server) ClientConfig() gnmiclient.Config {
	return gnmiclient.Config{
		AddressTemplate: "{hostname}." + domain + ":57400",
		Username:        Username,
		Password:        Password,
		CAFile:          s.caFile,
		Dial: func(ctx context.Context, _ string) (net.Conn, error) {
			return s.listener.DialContext(ctx)
		},
	}
}

// authenticate checks the username and the password the way SR Linux does: both travel
// in the metadata of the call, and a wrong pair is answered with Unauthenticated.
func authenticate(ctx context.Context) error {
	md, _ := metadata.FromIncomingContext(ctx)
	if first(md.Get("username")) != Username || first(md.Get("password")) != Password {
		return status.Error(codes.Unauthenticated, "Username or password is not valid")
	}
	return nil
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// SetConfig stores value under path, as if it had been configured before the test.
func (s *Server) SetConfig(path string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.config[canonical(path)] = mustJSON(value)
}

// Config returns a copy of the configuration: one entry per leaf and per list entry.
func (s *Server) Config() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()

	config := make(map[string]string, len(s.config))
	for path, value := range s.config {
		config[path] = string(value)
	}
	return config
}

// RejectSets makes every Set go through validate, which sees the configuration the Set
// would leave. When it returns an error the Set changes nothing, like a failed commit.
func (s *Server) RejectSets(validate func(config map[string]json.RawMessage) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.validate = validate
}

// Gets returns how many Get calls the server answered.
func (s *Server) Gets() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets
}

// Sets returns the Set requests the server received, accepted or not.
func (s *Server) Sets() []*gpb.SetRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*gpb.SetRequest(nil), s.sets...)
}

// Get implements the gNMI service.
//
// SR Linux answers a Get with one notification per path, and a notification without
// updates when the path is valid but holds nothing. A leaf comes back under its own path.
// A list that is asked for without a key comes back under its parent, as an object that
// holds the list. A list entry without other leaves comes back as an empty object.
func (s *Server) Get(_ context.Context, request *gpb.GetRequest) (*gpb.GetResponse, error) {
	if request.GetEncoding() != gpb.Encoding_JSON_IETF {
		return nil, status.Errorf(codes.InvalidArgument, "encoding %s is not supported", request.GetEncoding())
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets++

	store := s.config
	if request.GetType() == gpb.GetRequest_STATE {
		store = s.state
	}

	response := &gpb.GetResponse{}
	now := time.Now().UnixNano()
	for _, requested := range request.GetPath() {
		notification := &gpb.Notification{Timestamp: now}
		path := gnmiclient.PathString(requested)

		if value, ok := store[path]; ok {
			notification.Update = append(notification.Update, &gpb.Update{Path: qualify(requested), Val: jsonValue(value)})
		} else if entries := listEntries(store, requested); len(entries) > 0 {
			elems := requested.GetElem()
			list := elems[len(elems)-1].GetName()
			notification.Update = append(notification.Update, &gpb.Update{
				Path: qualify(&gpb.Path{Elem: elems[:len(elems)-1]}),
				Val:  jsonValue(mustJSON(map[string]any{list: entries})),
			})
		}
		response.Notification = append(response.Notification, notification)
	}
	return response, nil
}

// listEntries returns the keys of the entries of the list at path, when path names a list
// without a key.
func listEntries(store map[string]json.RawMessage, path *gpb.Path) []map[string]string {
	elems := path.GetElem()
	if len(elems) == 0 || len(elems[len(elems)-1].GetKey()) > 0 {
		return nil
	}
	prefix := gnmiclient.PathString(path) + "["

	var stored []string
	for candidate := range store {
		if strings.HasPrefix(candidate, prefix) {
			stored = append(stored, candidate)
		}
	}
	sort.Strings(stored)

	var entries []map[string]string
	for _, candidate := range stored {
		parsed, err := gnmiclient.ParsePath(candidate)
		if err != nil || len(parsed.GetElem()) != len(elems) {
			continue
		}
		entries = append(entries, parsed.GetElem()[len(elems)-1].GetKey())
	}
	return entries
}

// Set implements the gNMI service. Deletes are applied before updates, and the request
// is applied as a whole or not at all.
//
// An update must be a leaf, or an empty object that creates a list entry: those are the
// two forms the reconciler writes.
func (s *Server) Set(_ context.Context, request *gpb.SetRequest) (*gpb.SetResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sets = append(s.sets, request)

	next := make(map[string]json.RawMessage, len(s.config))
	for path, value := range s.config {
		next[path] = value
	}

	response := &gpb.SetResponse{Timestamp: time.Now().UnixNano()}
	for _, deleted := range request.GetDelete() {
		path := gnmiclient.PathString(deleted)
		for stored := range next {
			if stored == path || strings.HasPrefix(stored, path+"/") {
				delete(next, stored)
			}
		}
		response.Response = append(response.Response, &gpb.UpdateResult{Path: deleted, Op: gpb.UpdateResult_DELETE})
	}
	for _, update := range request.GetUpdate() {
		value := update.GetVal().GetJsonIetfVal()
		if value == nil {
			return nil, status.Error(codes.InvalidArgument, "the value is not JSON_IETF")
		}
		if trimmed := strings.TrimSpace(string(value)); strings.HasPrefix(trimmed, "{") && trimmed != "{}" {
			return nil, status.Error(codes.Unimplemented, "the test server takes leaves and empty list entries only")
		}
		next[gnmiclient.PathString(update.GetPath())] = json.RawMessage(value)
		response.Response = append(response.Response, &gpb.UpdateResult{Path: update.GetPath(), Op: gpb.UpdateResult_UPDATE})
	}

	if s.validate != nil {
		if err := s.validate(next); err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	}
	s.config = next
	return response, nil
}

// SetState stores value under the state leaf at path and reports it to the subscribers
// of that path.
func (s *Server) SetState(path string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()

	path = canonical(path)
	s.state[path] = mustJSON(value)
	s.publish(path, &gpb.Notification{
		Timestamp: time.Now().UnixNano(),
		Update:    []*gpb.Update{stateUpdate(path, s.state[path])},
	})
}

// DeleteState removes the state at path and everything under it, and reports the delete
// to the subscribers of anything that was removed.
func (s *Server) DeleteState(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	path = canonical(path)
	notification := &gpb.Notification{
		Timestamp: time.Now().UnixNano(),
		Delete:    []*gpb.Path{qualify(mustPath(path))},
	}
	for stored := range s.state {
		if stored == path || strings.HasPrefix(stored, path+"/") {
			delete(s.state, stored)
			s.publish(stored, notification)
		}
	}
}

// publish sends notification to the subscribers whose paths cover the leaf at path. The
// caller holds the lock.
func (s *Server) publish(path string, notification *gpb.Notification) {
	leaf := mustPath(path)
	response := &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_Update{Update: notification}}
	for sub := range s.subscribers {
		if sub.covers(leaf) {
			sub.send(response)
		}
	}
}

// Subscribers returns how many Subscribe streams are open and past their initial values.
func (s *Server) Subscribers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subscribers)
}

// DropSubscribers ends every open Subscribe stream with an error, as a router that
// restarts would.
func (s *Server) DropSubscribers() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for sub := range s.subscribers {
		close(sub.dropped)
		delete(s.subscribers, sub)
	}
}

// Subscribe implements the gNMI service for on-change streams: it sends the state that
// matches the subscription, then the marker that ends the initial values, then every
// change.
//
// SR Linux reports a leaf under the path of its container, as an object with the leaf in
// it, and so does this server.
func (s *Server) Subscribe(stream gpb.GNMI_SubscribeServer) error {
	request, err := stream.Recv()
	if err != nil {
		return err
	}
	list := request.GetSubscribe()
	if list == nil || list.GetMode() != gpb.SubscriptionList_STREAM {
		return status.Error(codes.InvalidArgument, "the test server takes stream subscriptions only")
	}

	sub := &subscriber{
		updates: make(chan *gpb.SubscribeResponse, 64),
		dropped: make(chan struct{}),
		done:    make(chan struct{}),
	}
	for _, subscription := range list.GetSubscription() {
		if subscription.GetMode() != gpb.SubscriptionMode_ON_CHANGE {
			return status.Error(codes.InvalidArgument, "the test server takes on-change subscriptions only")
		}
		sub.paths = append(sub.paths, subscription.GetPath())
	}

	s.mu.Lock()
	var paths []string
	for path := range s.state {
		if sub.covers(mustPath(path)) {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	initial := &gpb.Notification{Timestamp: time.Now().UnixNano()}
	for _, path := range paths {
		initial.Update = append(initial.Update, stateUpdate(path, s.state[path]))
	}
	s.subscribers[sub] = struct{}{}
	s.mu.Unlock()

	defer func() {
		// Closed before the lock is taken: a sender that holds the lock is released.
		close(sub.done)
		s.mu.Lock()
		delete(s.subscribers, sub)
		s.mu.Unlock()
	}()

	if len(initial.Update) > 0 {
		if err := stream.Send(&gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_Update{Update: initial}}); err != nil {
			return err
		}
	}
	if err := stream.Send(&gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_SyncResponse{SyncResponse: true}}); err != nil {
		return err
	}

	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case <-sub.dropped:
			return status.Error(codes.Unavailable, "the test server dropped the subscription")
		case response := <-sub.updates:
			if err := stream.Send(response); err != nil {
				return err
			}
		}
	}
}

// covers reports whether one of the paths of the subscription matches leaf or one of its
// ancestors. A key written as "*" matches any value.
func (sub *subscriber) covers(leaf *gpb.Path) bool {
	for _, path := range sub.paths {
		if matches(path, leaf) {
			return true
		}
	}
	return false
}

func matches(pattern, leaf *gpb.Path) bool {
	if len(pattern.GetElem()) > len(leaf.GetElem()) {
		return false
	}
	for i, want := range pattern.GetElem() {
		got := leaf.GetElem()[i]
		if want.GetName() != got.GetName() {
			return false
		}
		for key, value := range want.GetKey() {
			if value != "*" && got.GetKey()[key] != value {
				return false
			}
		}
	}
	return true
}

// send queues response for the stream, unless the stream has ended.
func (sub *subscriber) send(response *gpb.SubscribeResponse) {
	select {
	case sub.updates <- response:
	case <-sub.done:
	}
}

// stateUpdate writes the leaf at path the way SR Linux streams it: under the path of the
// container, as an object with the leaf in it.
func stateUpdate(path string, value json.RawMessage) *gpb.Update {
	elems := mustPath(path).GetElem()
	leaf := elems[len(elems)-1].GetName()
	return &gpb.Update{
		Path: qualify(&gpb.Path{Elem: elems[:len(elems)-1]}),
		Val:  jsonValue(mustJSON(map[string]json.RawMessage{leaf: value})),
	}
}

// qualify returns path with the module names SR Linux adds to some elements.
func qualify(path *gpb.Path) *gpb.Path {
	qualified := &gpb.Path{}
	for _, elem := range path.GetElem() {
		name := elem.GetName()
		if module, ok := modules[name]; ok {
			name = module + ":" + name
		}
		qualified.Elem = append(qualified.Elem, &gpb.PathElem{Name: name, Key: elem.GetKey()})
	}
	return qualified
}

func jsonValue(value json.RawMessage) *gpb.TypedValue {
	return &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: value}}
}

// canonical rewrites path the way the server stores it. A path the tests wrote wrong is
// a bug in the test, so it panics.
func canonical(path string) string {
	return gnmiclient.PathString(mustPath(path))
}

func mustPath(path string) *gpb.Path {
	parsed, err := gnmiclient.ParsePath(path)
	if err != nil {
		panic(fmt.Sprintf("gnmitest: %v", err))
	}
	return parsed
}

func mustJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("gnmitest: %v", err))
	}
	return encoded
}

// newCertificates makes a certificate authority and a server certificate signed by it,
// valid for every name in the test domain. It returns the server certificate with its key
// and the CA in PEM.
func newCertificates(t testing.TB) (tls.Certificate, []byte) {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating the CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "gnmitest CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("creating the CA: %v", err)
	}

	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating the server key: %v", err)
	}
	serverTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "gnmitest router"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"*." + domain},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, caTemplate, &serverKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("creating the server certificate: %v", err)
	}

	certificate := tls.Certificate{Certificate: [][]byte{serverDER}, PrivateKey: serverKey}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	return certificate, caPEM
}
