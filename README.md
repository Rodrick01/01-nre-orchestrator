# 01-nre-orchestrator

[![ci](https://github.com/Rodrick01/01-nre-orchestrator/actions/workflows/ci.yml/badge.svg)](https://github.com/Rodrick01/01-nre-orchestrator/actions/workflows/ci.yml)

Two network automation agents for a small spine-leaf fabric on Containerlab (Nokia SR
Linux), with NetBox as the inventory.

**A lab project.** The reconciler configures real routers over gNMI, and CI checks that on
SR Linux on every push. The LLM agent is an experiment that writes proposals and never
touches a router. What is real and what is not is listed below.

## What is here

- `cmd/reconciler`: reads the spines and the leaves from NetBox, derives the ASN and the
  loopback of each node from its hostname (`spine1`, `leaf2`), records the loopback in
  NetBox and configures the router over gNMI. It reads the configuration first and writes
  only what differs. It works on several nodes at a time, with a timeout per node.
- `cmd/aico`: an experiment. It subscribes to the state of the BGP sessions of the routers.
  When a session goes down, one LLM drafts a mitigation, a second LLM reviews it, and the
  result is written to a file.
- `cmd/seed`: fills an empty NetBox with the inventory of the lab.
- `topology.yaml`: a Clos fabric with two spines and two leaves.
- `docker-compose.yml`: NetBox, Postgres, Redis and the agents.
- `scripts/e2e.sh`: the end-to-end check that CI runs. `e2e/` holds its Go test.

## What is real and what is not

Real, covered by unit tests and checked end to end in CI, against SR Linux 26.7.2 routers
and NetBox 3.7.8:

- The gNMI client (`internal/gnmiclient`): Get, Set and on-change Subscribe over gRPC with
  TLS, with the `openconfig/gnmi` protobufs and JSON_IETF values. Its unit tests run
  against a gNMI server inside the test process, with TLS and the credential check on.
- The fabric controller (`internal/fabric`). On each node it keeps in place:
  - the `system0` loopback with the /32 of the node, attached to the `default` network
    instance;
  - BGP with the autonomous system and the router ID of the node, and IPv4 unicast
    enabled, because SR Linux refuses a BGP instance without an address family.

  It is idempotent: a router that is already as wanted gets no Set. An address on the
  loopback that is not the one of the plan is removed.
- The BGP session sensor (`internal/sensor`): a gNMI subscription that reports every
  change of state of a session. It subscribes again when the stream breaks, which only
  the unit tests cover.
- The NetBox client and the seeding. NetBox refuses a device without a site, a device
  type and a role, and a device type without a manufacturer: the seeding creates them.
- The ASN and loopback plan, a pure function of the hostname, with its limits.
- The reconciler loop: bounded concurrency, one failing node does not stop the rest, and
  the run ends with an error when a node could not be reconciled.

Real and covered by unit tests only:

- The two LLM providers, Claude through the official Go SDK and Gemini over REST. The
  tests run them against a local server. Nothing in this repository calls the real APIs
  in a test, so the answers of the real models have not been checked here.

Limits:

- `aico` proposes and never applies. What a model returns is advice for a person or a
  rule to act on: it is saved as it came, and it is not validated against the data model
  of the router. `aico` has no code that writes to a router: it holds the read-only type
  of the gNMI client, and a test keeps it that way.
- The reconciler configures the loopback and the BGP instance, not the links between the
  routers or the BGP neighbors. After a run every router has BGP up with no session. The
  session that CI takes down is built by the test and removed when it ends.
- There is no eBPF sensor. An XDP program cannot be attached inside SR Linux from here,
  and the simulated one was removed.
- One release of SR Linux was tested, the one pinned in `topology.yaml`. The paths come
  from the YANG modules Nokia publishes for it.
- The credentials in `docker-compose.yml`, `.env.example` and `scripts/e2e.sh` are lab
  defaults, and they are public: the NetBox token is the default of the netbox-docker
  project, and `admin` / `NokiaSrl1!` is the login Containerlab gives SR Linux.

## Status

CI runs three jobs on every push to `main` and on every pull request:

- `gofmt`, `go vet`, `go build` and `go test -race`.
- The container image build.
- An end-to-end job on a GitHub runner, with Containerlab, four SR Linux routers and
  NetBox. `scripts/e2e.sh` runs `make deploy` and then checks, from outside the agents:
  - After the first run of the reconciler, a gNMI Get with `gnmic` shows the ASN, the
    router ID and the loopback of the plan on each of the four routers, and the routers
    report the loopback and BGP as up. NetBox has the four devices and one address per
    loopback.
  - A second run from `docker compose` and a third from a shell write nothing. The
    reconciler says so, and the time of the last commit of every router does not move.
    SR Linux moves that time on every Set, also on one that changes nothing.
  - Without the CA of the lab the reconciler refuses the certificate of every router,
    and with `GNMI_TLS_SKIP_VERIFY=true` it accepts them.
  - An ASN and a loopback address changed by hand on one router are put back, and the
    other three get no commit.
  - The `aico` container subscribes to the four routers. A Go test then builds a BGP
    session between `spine1` and `leaf1`, takes it down and gets the event from the
    sensor. The event goes through the advisor with scripted models in place of the real
    ones, and comes out as a proposal file. The `aico` container logs the same lost
    session.

What CI does not cover: the real LLM APIs. It has no keys, so `aico` runs there without
asking for proposals, and the step from an event to a proposal is tested with scripted
models.

## Run

The lab needs a Linux host with Docker, [Containerlab](https://containerlab.dev) and
`make`. Containerlab is run with `sudo`. With everything up the lab used about 9 GB of
memory on the CI runner.

```bash
make deploy     # build the image, start NetBox, deploy the fabric, seed NetBox, start the agents
make logs       # follow the agents
make reconcile  # run the reconciler once more
make destroy    # remove everything
```

NetBox answers at `http://localhost:8000` (`admin` / `admin` by default). It is published
on the loopback address of the host only, because those defaults are public. To open it
from another machine, forward the port: `ssh -L 8000:localhost:8000 <host>`.

`make e2e` runs the check of CI on a host where the lab is not deployed yet. It also needs
Go, `jq`, `curl` and [gnmic](https://gnmic.openconfig.net).

The unit tests need Go only:

```bash
go test ./...
```

### How the agents reach the routers

Containerlab names the nodes `clab-datacenter-fabric-spine1` and so on, and writes those
names to `/etc/hosts` on the host. The agents build the address of a node from its name
with a template, and both ways of running them use those names:

- From a shell on the host, the names resolve as they are.
- In `docker compose`, the agents use host networking, and Docker copies the `/etc/hosts`
  of the host into a container when it starts. The fabric has to be deployed before the
  agents start, which is the order of `make deploy`.

SR Linux serves gNMI with TLS on port 57400. Containerlab creates a certificate authority
for the lab in `clab-datacenter-fabric/.tls/ca/ca.pem` and signs the certificate of each
router with it, valid for the name above. The agents verify the routers against that
file. `GNMI_TLS_SKIP_VERIFY=true` turns the verification off and is not needed in the
lab.

| Variable | Default | Meaning |
| --- | --- | --- |
| `NETBOX_URL`, `NETBOX_TOKEN` | none, required | NetBox and its API token. |
| `GNMI_ADDRESS_TEMPLATE` | `clab-datacenter-fabric-{hostname}:57400` | Host and port of a node. `{hostname}` is its name in NetBox. |
| `GNMI_USERNAME`, `GNMI_PASSWORD` | none, required | Login of the routers. It travels in the metadata of each call, over TLS only. |
| `GNMI_CA_FILE` | the system roots | PEM file with the CA that signs the certificates of the routers. |
| `GNMI_TLS_SKIP_VERIFY` | `false` | `true` accepts any certificate. For a lab without the CA file. |
| `AICO_TARGETS` | none, required | Routers that `aico` watches, by name, separated by commas. |
| `AICO_PROPOSALS_DIR` | `proposals` | Directory where `aico` writes the proposals. |
| `ANTHROPIC_API_KEY`, `GEMINI_API_KEY` | none | Keys of the two providers. |
| `ANTHROPIC_MODEL`, `GEMINI_MODEL` | `claude-opus-5-5`, `gemini-4-hydrogen` | Models. |

`docker-compose.yml` sets them for the lab and leaves the keys of the providers empty. To
run the reconciler from a shell against the lab:

```bash
export NETBOX_URL=http://localhost:8000
export NETBOX_TOKEN=0123456789abcdef0123456789abcdef01234567   # lab default
export GNMI_USERNAME=admin GNMI_PASSWORD='NokiaSrl1!'           # lab default
export GNMI_CA_FILE=clab-datacenter-fabric/.tls/ca/ca.pem
go run ./cmd/reconciler
```

### aico

`aico` needs credentials for both providers. Without `GEMINI_API_KEY` it logs the changes
of the BGP sessions and asks for no proposal: the review could not be done, and the draft
would be paid for and thrown away.

A proposal is a JSON file with the event, the names of the two providers and the text the
reviewer returned. In `docker compose` the files go to the `aico-proposals` volume:

```bash
docker compose exec aico ls proposals
docker compose exec aico cat proposals/<file>
```

Nothing reads those files. Applying one is a decision for a person.

When Claude declines a request for policy reasons, the API may serve it with another model
inside the same call (server-side fallbacks). A refusal that still comes back is an error.

## Next

- The underlay: addresses on the links and the BGP sessions between spines and leaves,
  taken from the cables in NetBox.
- The address of each node from its primary IP in NetBox, in place of the name template.
- A check of a proposal against the YANG model of the router before a person reads it.
- A limit on how often a flapping session can ask for a proposal.
- A manual workflow that runs `aico` against the real model APIs.

## License

MIT. See [LICENSE](LICENSE).
