# 01-nre-orchestrator

[![ci](https://github.com/Rodrick01/01-nre-orchestrator/actions/workflows/ci.yml/badge.svg)](https://github.com/Rodrick01/01-nre-orchestrator/actions/workflows/ci.yml)

Two network automation agents for a small spine-leaf fabric on Containerlab (Nokia SR
Linux), with NetBox as the inventory.

**Prototype.** The parts that talk to the routers are stubs. What is real and what is not
is listed below.

## What is here

- `cmd/reconciler`: reads the device list from NetBox, derives the ASN and the loopback of
  each node from its hostname (`spine1`, `leaf2`), records the loopback in NetBox and calls
  a fabric controller for each device. It uses a bounded worker pool and a timeout per
  device.
- `cmd/aico`: an experiment. Two sensors emit network events. For each event one LLM drafts
  a mitigation and a second LLM reviews it.
- `topology.yaml`: a Clos fabric with two spines and two leaves.
- `docker-compose.yml`: NetBox, Postgres, Redis and the two agents.

## What is real and what is not

Real:

- The NetBox REST client: it lists devices and creates IP addresses.
- The ASN and loopback allocation, a pure function of the hostname.
- The worker pool of the reconciler.
- The calls to the Anthropic and Gemini APIs.

Not real yet:

- gNMI. The controller reads no state and applies nothing: both calls are stubs.
- The sensors. They are simulated and each one emits a single fixed event after a few
  seconds.
- As a result, the LLM output is logged and never reaches a device.

## Status

- CI runs `gofmt`, `go vet`, `go build`, `go test` and the container image build on every
  push.
- The only tests are for the ASN and loopback allocation.
- `make deploy` has not been run end to end.
- The allocation has no upper bound: `leaf156` would get the invalid address
  `10.0.0.256/32`.
- The credentials in `docker-compose.yml` and `.env.example` are lab defaults.

## Run

```bash
go test ./...
NETBOX_URL=http://localhost:8000 NETBOX_TOKEN=<token> go run ./cmd/reconciler
```

## Next

- Real gNMI Get and Set against SR Linux.
- Real telemetry in place of the simulated sensors.
- Tests for the reconciler, and a bound on the allocation.
- The model limited to proposing a change. A rule or a person applies it.
