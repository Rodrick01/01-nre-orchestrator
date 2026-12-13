package gnmiclient

import (
	"context"
	"encoding/json"
	"fmt"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
)

// Writer is a gNMI connection that can also change the configuration of the router. It
// does everything a Client does.
type Writer struct {
	*Client
}

// DialWriter prepares a connection like Dial does, for code that writes to the router.
func DialWriter(cfg Config, hostname string) (*Writer, error) {
	client, err := Dial(cfg, hostname)
	if err != nil {
		return nil, err
	}
	return &Writer{Client: client}, nil
}

// Set deletes the paths in deletes and writes updates, in one transaction: the router
// applies everything or nothing.
func (w *Writer) Set(ctx context.Context, deletes []string, updates []Update) error {
	request := &gpb.SetRequest{}

	for _, path := range deletes {
		parsed, err := ParsePath(path)
		if err != nil {
			return err
		}
		request.Delete = append(request.Delete, parsed)
	}
	for _, update := range updates {
		parsed, err := ParsePath(update.Path)
		if err != nil {
			return err
		}
		if !json.Valid(update.Value) {
			return fmt.Errorf("the value for %s is not JSON", update.Path)
		}
		request.Update = append(request.Update, &gpb.Update{
			Path: parsed,
			Val:  &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: update.Value}},
		})
	}

	if _, err := w.rpc.Set(ctx, request); err != nil {
		return fmt.Errorf("gNMI Set on %s: %w", w.address, err)
	}
	return nil
}
