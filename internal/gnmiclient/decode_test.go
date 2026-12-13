package gnmiclient

import (
	"testing"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
)

func TestDecodeValue(t *testing.T) {
	tests := []struct {
		name  string
		value *gpb.TypedValue
		want  string
	}{
		{"JSON_IETF leaf", &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: []byte(`"enable"`)}}, `"enable"`},
		{"JSON_IETF object", &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: []byte(`{"session-state": "idle"}`)}}, `{"session-state": "idle"}`},
		{"JSON", &gpb.TypedValue{Value: &gpb.TypedValue_JsonVal{JsonVal: []byte(`65000`)}}, `65000`},
		{"string", &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "established"}}, `"established"`},
		{"ASCII", &gpb.TypedValue{Value: &gpb.TypedValue_AsciiVal{AsciiVal: "up"}}, `"up"`},
		{"integer", &gpb.TypedValue{Value: &gpb.TypedValue_IntVal{IntVal: -1}}, `-1`},
		{"unsigned integer", &gpb.TypedValue{Value: &gpb.TypedValue_UintVal{UintVal: 4294967295}}, `4294967295`},
		{"boolean", &gpb.TypedValue{Value: &gpb.TypedValue_BoolVal{BoolVal: true}}, `true`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeValue(tt.value)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(got) != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestDecodeValueRejectsWhatIsNotJSON(t *testing.T) {
	tests := []struct {
		name  string
		value *gpb.TypedValue
	}{
		{"JSON_IETF bytes that are not JSON", &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: []byte(`enable`)}}},
		{"no value", &gpb.TypedValue{}},
		{"bytes", &gpb.TypedValue{Value: &gpb.TypedValue_BytesVal{BytesVal: []byte{1, 2}}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := decodeValue(tt.value); err == nil {
				t.Errorf("expected an error, got %s", got)
			}
		})
	}
}

func TestFullPathDropsTheModuleNames(t *testing.T) {
	// The shape of an answer of SR Linux: the module in front of the elements where it
	// changes, and a key whose value has a colon of its own.
	prefix := &gpb.Path{Elem: []*gpb.PathElem{
		{Name: "srl_nokia-network-instance:network-instance", Key: map[string]string{"name": "default"}},
		{Name: "protocols"},
	}}
	path := &gpb.Path{Elem: []*gpb.PathElem{
		{Name: "srl_nokia-bgp:bgp"},
		{Name: "neighbor", Key: map[string]string{"peer-address": "2001:db8::1"}},
	}}

	want := "/network-instance[name=default]/protocols/bgp/neighbor[peer-address=2001:db8::1]"
	if got := fullPath(prefix, path); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
