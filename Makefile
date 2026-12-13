.PHONY: all build test deploy seed reconcile e2e diagnostics destroy logs

CLAB_TOPO := topology.yaml
COMPOSE   := docker compose -f docker-compose.yml

all: deploy

# Build the image that holds the agents and the seeding command.
build:
	docker build -t nre-agents:latest .

test:
	go test ./...

# Start NetBox, deploy the fabric, fill the inventory and start the agents.
# The fabric goes before the agents: they need the names and the CA that Containerlab
# creates. The seeding waits for NetBox, which takes a few minutes on the first start.
deploy: build
	$(COMPOSE) up -d postgres redis redis-cache netbox
	sudo containerlab deploy -t $(CLAB_TOPO)
	$(COMPOSE) run --rm seed
	$(COMPOSE) up -d reconciler aico

# Create the lab inventory in NetBox. Running it again changes nothing.
seed:
	$(COMPOSE) run --rm seed

# Run the reconciler once more and show its log.
reconcile:
	$(COMPOSE) run --rm reconciler

# Deploy the lab and check it against the routers. See scripts/e2e.sh for what it needs.
e2e:
	bash scripts/e2e.sh

# Print the state of the lab: containers, logs and the configuration of the routers.
diagnostics:
	bash scripts/diagnostics.sh

# Remove the fabric, the containers, the NetBox data and the proposals.
destroy:
	sudo containerlab destroy -t $(CLAB_TOPO) --cleanup
	$(COMPOSE) --profile tools down -v

logs:
	$(COMPOSE) logs -f aico reconciler
