package gnmiclient

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setEnv sets the gNMI variables for one test. A variable that is not in values is set
// to the empty string, which the configuration reads as not set.
func setEnv(t *testing.T, values map[string]string) {
	t.Helper()
	for _, name := range []string{"GNMI_ADDRESS_TEMPLATE", "GNMI_USERNAME", "GNMI_PASSWORD", "GNMI_CA_FILE", "GNMI_TLS_SKIP_VERIFY"} {
		t.Setenv(name, values[name])
	}
}

func TestConfigFromEnvDefaults(t *testing.T) {
	setEnv(t, map[string]string{"GNMI_USERNAME": "someone", "GNMI_PASSWORD": "something"})

	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg.Address("leaf1"); got != "clab-datacenter-fabric-leaf1:57400" {
		t.Errorf("got address %q", got)
	}
	if cfg.SkipVerify {
		t.Error("the certificate should be verified unless the flag is set")
	}
	if cfg.CAFile != "" {
		t.Errorf("got CA file %q, want none", cfg.CAFile)
	}
}

func TestConfigFromEnvReadsEverySetting(t *testing.T) {
	setEnv(t, map[string]string{
		"GNMI_ADDRESS_TEMPLATE": "{hostname}.lab.example:50052",
		"GNMI_USERNAME":         "someone",
		"GNMI_PASSWORD":         "something",
		"GNMI_CA_FILE":          "/etc/lab/ca.pem",
		"GNMI_TLS_SKIP_VERIFY":  "true",
	})

	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg.Address("spine2"); got != "spine2.lab.example:50052" {
		t.Errorf("got address %q", got)
	}
	if cfg.Username != "someone" || cfg.Password != "something" || cfg.CAFile != "/etc/lab/ca.pem" || !cfg.SkipVerify {
		t.Errorf("got %+v", cfg)
	}
}

func TestConfigFromEnvRejectsWhatCannotWork(t *testing.T) {
	valid := map[string]string{"GNMI_USERNAME": "someone", "GNMI_PASSWORD": "something"}

	tests := []struct {
		name     string
		variable string
		value    string
		want     string
	}{
		{"no username", "GNMI_USERNAME", "", "GNMI_USERNAME"},
		{"no password", "GNMI_PASSWORD", "", "GNMI_PASSWORD"},
		{"template without the placeholder", "GNMI_ADDRESS_TEMPLATE", "router:57400", "{hostname}"},
		{"flag that is not a boolean", "GNMI_TLS_SKIP_VERIFY", "maybe", "GNMI_TLS_SKIP_VERIFY"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values := map[string]string{tt.variable: tt.value}
			for name, value := range valid {
				if _, set := values[name]; !set {
					values[name] = value
				}
			}
			setEnv(t, values)

			_, err := ConfigFromEnv()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error that names %s", err, tt.want)
			}
		})
	}
}

func TestTLSConfig(t *testing.T) {
	t.Run("system roots by default", func(t *testing.T) {
		cfg, err := Config{}.tlsConfig()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.RootCAs != nil || cfg.InsecureSkipVerify {
			t.Errorf("got %+v, want the defaults of crypto/tls", cfg)
		}
	})

	t.Run("skip verification only when asked", func(t *testing.T) {
		cfg, err := Config{SkipVerify: true}.tlsConfig()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !cfg.InsecureSkipVerify {
			t.Error("the flag should turn the verification off")
		}
	})

	t.Run("missing CA file", func(t *testing.T) {
		if _, err := (Config{CAFile: filepath.Join(t.TempDir(), "missing.pem")}).tlsConfig(); err == nil {
			t.Error("expected an error")
		}
	})

	t.Run("CA file without a certificate", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "empty.pem")
		if err := os.WriteFile(path, []byte("not a certificate\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := (Config{CAFile: path}).tlsConfig(); err == nil {
			t.Error("expected an error")
		}
	})
}
