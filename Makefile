.PHONY: all build test deploy destroy logs

CLAB_TOPO := topology.yaml
COMPOSE   := docker compose -f docker-compose.yml

all: deploy

# Build the image that holds both agents.
build:
	docker build -t nre-agents:latest .

test:
	go test ./...

# Start NetBox, deploy the fabric and start the agents.
# NetBox takes a while to come up: the agents restart until it answers.
deploy: build
	$(COMPOSE) up -d postgres redis redis-cache netbox
	sudo clab deploy -t $(CLAB_TOPO)
	$(COMPOSE) up -d aico reconciler

# Remove the fabric, the containers and the NetBox data.
destroy:
	sudo clab destroy -t $(CLAB_TOPO) --cleanup
	$(COMPOSE) down -v

logs:
	$(COMPOSE) logs -f aico reconciler
