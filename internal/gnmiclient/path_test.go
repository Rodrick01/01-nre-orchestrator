package gnmiclient

import (
	"testing"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/protobuf/proto"
)

func elem(name string, keys ...string) *gpb.PathElem {
	e := &gpb.PathElem{Name: name}
	for i := 0; i+1 < len(keys); i += 2 {
		if e.Key == nil {
			e.Key = make(map[string]string)
		}
		e.Key[keys[i]] = keys[i+1]
	}
	return e
}

func TestParsePath(t *testing.T) {
	tests := []struct {
		path string
		want []*gpb.PathElem
	}{
		{"/", nil},
		{"/system/name/host-name", []*gpb.PathElem{elem("system"), elem("name"), elem("host-name")}},
		{
			// The slash in the interface name and the one in the prefix belong to the keys.
			"/interface[name=ethernet-1/1]/subinterface[index=0]/ipv4/address[ip-prefix=10.0.0.11/32]",
			[]*gpb.PathElem{
				elem("interface", "name", "ethernet-1/1"),
				elem("subinterface", "index", "0"),
				elem("ipv4"),
				elem("address", "ip-prefix", "10.0.0.11/32"),
			},
		},
		{
			"/network-instance[name=default]/protocols/bgp/neighbor[peer-address=*]/session-state",
			[]*gpb.PathElem{
				elem("network-instance", "name", "default"),
				elem("protocols"),
				elem("bgp"),
				elem("neighbor", "peer-address", "*"),
				elem("session-state"),
			},
		},
		{"/list[a=1][b=2]", []*gpb.PathElem{elem("list", "a", "1", "b", "2")}},
		{`/list[name=a\]b\\c]/leaf`, []*gpb.PathElem{elem("list", "name", `a]b\c`), elem("leaf")}},
		{"/neighbor[peer-address=fe80::1%ethernet-1/1.0]", []*gpb.PathElem{elem("neighbor", "peer-address", "fe80::1%ethernet-1/1.0")}},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			got, err := ParsePath(tt.path)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if want := (&gpb.Path{Elem: tt.want}); !proto.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
			if back := PathString(got); back != tt.path {
				t.Errorf("PathString gave %q, want the path that was parsed", back)
			}
		})
	}
}

func TestParsePathRejectsMalformedPaths(t *testing.T) {
	paths := []string{
		"",
		"system/name",
		"/system//name",
		"/system/",
		"/interface[name=system0",
		"/interface[name]",
		"/interface[=system0]",
		"/interface[name=system0]x",
		`/interface[name=system0\`,
	}

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			if got, err := ParsePath(path); err == nil {
				t.Errorf("expected an error, got %v", got)
			}
		})
	}
}

func TestPathStringSortsTheKeys(t *testing.T) {
	path := &gpb.Path{Elem: []*gpb.PathElem{elem("list", "b", "2", "a", "1")}}
	if got := PathString(path); got != "/list[a=1][b=2]" {
		t.Errorf("got %q", got)
	}
}
