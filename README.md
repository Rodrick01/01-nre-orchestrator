# 01-nre-orchestrator

[![ci](https://github.com/Rodrick01/01-nre-orchestrator/actions/workflows/ci.yml/badge.svg)](https://github.com/Rodrick01/01-nre-orchestrator/actions/workflows/ci.yml)

Two network automation agents for a small spine-leaf fabric on Containerlab (Nokia SR
Linux), with NetBox as the inventory.

**Prototype.** The parts that talk to the routers are stubs. What is real and what is not
is listed below.

## What is here

- `cmd/reconciler`: reads the spines and the leaves from NetBox, derives the ASN and the
  loopback of each node from its hostname (`spine1`, `leaf2`), records the loopback in
  NetBox and hands the node to a fabric controller. It works on several nodes at a time,
  with a timeout per node.
- `cmd/aico`: an experiment. Two sensors emit network events. For each event one LLM
  drafts a mitigation and a second LLM reviews it.
- `topology.yaml`: a Clos fabric with two spines and two leaves.
- `docker-compose.yml`: NetBox, Postgres, Redis and the two agents.

## What is real and what is not

Real, and covered by tests:

- The NetBox client. It lists devices page by page, and it creates an address only when
  NetBox does not have it yet.
- The ASN and loopback plan, a pure function of the hostname, with its limits.
- The reconciler loop: bounded concurrency, and one failing node does not stop the rest.
- The two LLM providers, Claude through the official Go SDK and Gemini over REST. The
  tests run them against a local server, never against the real APIs.

Not real yet:

- gNMI. The controller reads no state and applies nothing: both calls are stubs.
- The sensors. They are simulated and each one emits a single fixed event after a few
  seconds.
- As a result, what the models propose is logged and never reaches a device.

## Status

- CI runs `gofmt`, `go vet`, `go build`, `go test` and the container image build on every
  push.
- `make deploy` has not been run end to end.
- The credentials in `docker-compose.yml` and `.env.example` are lab defaults.

## Run

```bash
go test ./...
NETBOX_URL=http://localhost:8000 NETBOX_TOKEN=<token> go run ./cmd/reconciler
```

`aico` needs credentials for both providers: `ANTHROPIC_API_KEY` and `GEMINI_API_KEY`. The
models can be changed with `ANTHROPIC_MODEL` and `GEMINI_MODEL`; the defaults are
`claude-opus-5-5` and `gemini-4-hydrogen`.

When Claude declines a request for policy reasons, the API may serve it with another model
inside the same call (server-side fallbacks). A refusal that still comes back is an error.

## Next

- Real gNMI Get and Set against SR Linux.
- Real telemetry in place of the simulated sensors.
- The model limited to proposing a change. A rule or a person applies it.

## License

MIT. See [LICENSE](LICENSE).
