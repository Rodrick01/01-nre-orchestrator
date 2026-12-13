package gnmiclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

const (
	// hostnamePlaceholder is replaced by the name of the node in the address template.
	hostnamePlaceholder = "{hostname}"

	// DefaultAddressTemplate matches the names Containerlab gives the nodes of the lab in
	// topology.yaml, and the port of the gRPC server of SR Linux.
	DefaultAddressTemplate = "clab-datacenter-fabric-" + hostnamePlaceholder + ":57400"
)

// Config says how to reach the gNMI server of a node and how to log in.
type Config struct {
	// AddressTemplate is the host and port of a node, with {hostname} where the name of
	// the node goes.
	AddressTemplate string

	Username string
	Password string

	// CAFile is a PEM file with the certificate authorities that sign the certificates of
	// the routers. When it is empty the system roots are used.
	CAFile string

	// SkipVerify turns off the verification of the certificate of the router. The
	// connection is still encrypted, but nothing proves who is on the other end.
	SkipVerify bool

	// Dial, when it is set, opens the connection to an address in place of the network.
	// The tests use it to reach a server that runs in the same process.
	Dial func(ctx context.Context, address string) (net.Conn, error)
}

// ConfigFromEnv reads the settings from the environment:
//
//	GNMI_ADDRESS_TEMPLATE  host:port of a node, default DefaultAddressTemplate
//	GNMI_USERNAME          required
//	GNMI_PASSWORD          required
//	GNMI_CA_FILE           PEM file with the CA of the routers, default the system roots
//	GNMI_TLS_SKIP_VERIFY   "true" to accept any certificate, default "false"
func ConfigFromEnv() (Config, error) {
	cfg := Config{
		AddressTemplate: os.Getenv("GNMI_ADDRESS_TEMPLATE"),
		Username:        os.Getenv("GNMI_USERNAME"),
		Password:        os.Getenv("GNMI_PASSWORD"),
		CAFile:          os.Getenv("GNMI_CA_FILE"),
	}
	if cfg.AddressTemplate == "" {
		cfg.AddressTemplate = DefaultAddressTemplate
	}

	if raw := os.Getenv("GNMI_TLS_SKIP_VERIFY"); raw != "" {
		skip, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("GNMI_TLS_SKIP_VERIFY: %q is not true or false", raw)
		}
		cfg.SkipVerify = skip
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate reports the first setting that cannot work.
func (c Config) Validate() error {
	switch {
	case !strings.Contains(c.AddressTemplate, hostnamePlaceholder):
		return fmt.Errorf("GNMI_ADDRESS_TEMPLATE: %q has no %s", c.AddressTemplate, hostnamePlaceholder)
	case c.Username == "":
		return errors.New("GNMI_USERNAME is not set")
	case c.Password == "":
		return errors.New("GNMI_PASSWORD is not set")
	}
	return nil
}

// Address returns the host and port of the node named hostname.
func (c Config) Address(hostname string) string {
	return strings.ReplaceAll(c.AddressTemplate, hostnamePlaceholder, hostname)
}

// tlsConfig builds the TLS settings of the connection. TLS is always used: the password
// travels in the metadata of every call.
func (c Config) tlsConfig() (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}

	if c.SkipVerify {
		cfg.InsecureSkipVerify = true
		return cfg, nil
	}
	if c.CAFile == "" {
		return cfg, nil
	}

	pem, err := os.ReadFile(c.CAFile)
	if err != nil {
		return nil, fmt.Errorf("reading the CA file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("the CA file %s holds no certificate", c.CAFile)
	}
	cfg.RootCAs = pool
	return cfg, nil
}
