#!/usr/bin/env bash
# Prints the state of the lab: the containers, the logs of the agents and what every
# router has configured. It changes nothing, and it goes on when a command fails, so it
# can run on a lab that is half up.

set -uo pipefail
cd "$(dirname "$0")/.."

COMPOSE="docker compose -f docker-compose.yml --profile tools"
LAB=clab-datacenter-fabric
NODES="spine1 spine2 leaf1 leaf2"

section() { printf '\n##### %s\n' "$*"; }

section "host"
free -m
df -h / | tail -n 1

section "containers"
docker ps -a --format 'table {{.Names}}\t{{.Status}}\t{{.Image}}'

section "fabric"
sudo containerlab inspect -t topology.yaml
sed -n '/CLAB-datacenter-fabric-START/,/CLAB-datacenter-fabric-END/p' /etc/hosts
ls -l "$LAB/.tls/ca/"

for service in reconciler aico; do
  section "log of $service"
  $COMPOSE logs --no-log-prefix --tail 200 "$service"
done

section "proposals of aico"
$COMPOSE exec -T aico ls -la proposals

section "log of netbox (last lines)"
$COMPOSE logs --no-log-prefix --tail 30 netbox

for node in $NODES; do
  section "$node: loopback"
  docker exec "$LAB-$node" sr_cli "info from running /interface system0"
  section "$node: default network instance"
  docker exec "$LAB-$node" sr_cli "info from running /network-instance default"
  section "$node: BGP neighbors"
  docker exec "$LAB-$node" sr_cli "show network-instance default protocols bgp neighbor"
  section "$node: last commit"
  docker exec "$LAB-$node" sr_cli "info from state /system configuration last-change"
done

exit 0
