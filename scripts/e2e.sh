#!/usr/bin/env bash
# End-to-end check of the lab against real SR Linux routers.
#
# It runs "make deploy" on a host where the lab does not exist yet, and then checks, from
# outside the agents, what they did:
#
#   1. The first run of the reconciler wrote to the four routers. A gNMI Get with gnmic
#      shows the ASN, the router ID and the loopback of the plan on each one, and the
#      routers report the loopback and BGP as up.
#   2. NetBox holds the four devices and one address per loopback.
#   3. A second run from docker compose and a third one from a shell write nothing: the
#      reconciler says so, and the time of the last commit of every router has not moved.
#   4. Without the CA of the lab the reconciler refuses the certificates of the routers,
#      and with GNMI_TLS_SKIP_VERIFY=true it accepts them.
#   5. An ASN and a loopback address changed by hand on one router are put back, and the
#      other routers get no write.
#   6. aico subscribes to the four routers, and the test in e2e/ takes a BGP session down
#      and gets the event and a proposal file. The models in that test are scripted.
#
# Needs: docker with compose, containerlab, gnmic, jq, curl, go, and sudo for containerlab.
# It leaves the lab running. "make destroy" removes it.

set -euo pipefail
cd "$(dirname "$0")/.."

COMPOSE="docker compose -f docker-compose.yml"
LAB=clab-datacenter-fabric
CA=$LAB/.tls/ca/ca.pem
NETBOX_URL=http://localhost:8000

# Lab defaults, the same that docker-compose.yml uses. All of them are public.
NETBOX_TOKEN=${NETBOX_TOKEN:-0123456789abcdef0123456789abcdef01234567}
GNMI_USERNAME=${GNMI_USERNAME:-admin}
GNMI_PASSWORD=${GNMI_PASSWORD:-NokiaSrl1!}

# name:ASN:loopback of every node, as internal/ipam derives them from the name.
NODES="spine1:65000:10.0.0.11 spine2:65000:10.0.0.12 leaf1:65101:10.0.0.101 leaf2:65102:10.0.0.102"

IPV4=/interface[name=system0]/subinterface[index=0]/ipv4
BGP=/network-instance[name=default]/protocols/bgp
LAST_CHANGE=/system/configuration/last-change

step() { printf '\n=== %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

gnmi() {
  local node=$1
  shift
  gnmic -a "$LAB-$node:57400" -u "$GNMI_USERNAME" -p "$GNMI_PASSWORD" --tls-ca "$CA" -e json_ietf --timeout 20s "$@"
}

# gnmi_get NODE config|state PATH prints the JSON value at PATH, and nothing when the
# router holds no value there.
gnmi_get() {
  gnmi "$1" get --type "$2" --path "$3" | jq -c 'first(.[].updates[]?.values[])'
}

# expect NODE config|state PATH WANT fails unless the router answers WANT.
expect() {
  local got
  got=$(gnmi_get "$1" "$2" "$3") || fail "$1: gNMI Get of $3 failed"
  [ "$got" = "$4" ] || fail "$1 $3: got '$got', want '$4'"
  printf 'ok  %-7s %s = %s\n' "$1" "$3" "$got"
}

# expect_soon is expect for state that takes a moment to settle: it retries for a minute.
expect_soon() {
  local got="" deadline=$((SECONDS + 60))
  until got=$(gnmi_get "$1" "$2" "$3") && [ "$got" = "$4" ]; do
    [ "$SECONDS" -lt "$deadline" ] || fail "$1 $3: got '$got' after a minute, want '$4'"
    sleep 2
  done
  printf 'ok  %-7s %s = %s\n' "$1" "$3" "$got"
}

# last_changes prints the time of the last commit of every router, one per line. SR Linux
# moves it on every commit, also on one that writes the values it already has.
last_changes() {
  local entry node
  for entry in $NODES; do
    node=${entry%%:*}
    printf '%s %s\n' "$node" "$(gnmi_get "$node" state "$LAST_CHANGE")"
  done
}

# capture CMD... runs CMD, prints its output and leaves it in $log. It fails when CMD
# does, after the output is printed.
capture() {
  local status=0
  log=$("$@") || status=$?
  printf '%s\n' "$log"
  [ "$status" -eq 0 ] || fail "'$*' exited with status $status"
}

# summary_of prints the last "done" line of a reconciler log, which counts the nodes.
summary_of() {
  jq -cR 'fromjson? | select(.msg == "done")' <<<"$1" | tail -n 1
}

# check_summary SUMMARY CHANGED UNCHANGED fails unless the run ended with those counts.
check_summary() {
  jq -e --argjson changed "$2" --argjson unchanged "$3" \
    '.changed == $changed and .unchanged == $unchanged and .failed == 0 and .skipped == 0' <<<"$1" >/dev/null ||
    fail "the reconciler reported '$1', want changed=$2 unchanged=$3 failed=0 skipped=0"
  printf 'ok  the reconciler reported changed=%s unchanged=%s\n' "$2" "$3"
}

# run_from_shell [NAME=VALUE...] runs the reconciler binary on the host, where the names
# of the routers come from the /etc/hosts entries that Containerlab writes. The variables
# given replace the settings of the lab.
run_from_shell() {
  env NETBOX_URL="$NETBOX_URL" NETBOX_TOKEN="$NETBOX_TOKEN" \
    GNMI_USERNAME="$GNMI_USERNAME" GNMI_PASSWORD="$GNMI_PASSWORD" GNMI_CA_FILE="$CA" \
    "$@" bin/reconciler
}

netbox_count() {
  curl -fsS -H "Authorization: Token $NETBOX_TOKEN" -H 'Accept: application/json' "$NETBOX_URL$1" | jq .count
}

for tool in docker containerlab gnmic jq curl go; do
  command -v "$tool" >/dev/null || fail "$tool is not installed"
done

step "The lab must not exist yet"
[ -z "$(docker ps -aq --filter label=containerlab=datacenter-fabric)" ] || fail "the fabric is deployed: run 'make destroy' first"
[ -z "$($COMPOSE ps -aq)" ] || fail "the compose stack exists: run 'make destroy' first"
echo "ok  nothing is running"

step "make deploy"
make deploy

step "First run of the reconciler, started by make deploy"
reconciler=$($COMPOSE ps -aq reconciler)
deadline=$((SECONDS + 300))
until [ "$(docker inspect -f '{{.State.Status}} {{.State.ExitCode}}' "$reconciler")" = "exited 0" ]; do
  [ "$SECONDS" -lt "$deadline" ] || fail "the reconciler did not finish: $(docker inspect -f '{{.State.Status}} {{.State.ExitCode}}' "$reconciler")"
  sleep 2
done
capture $COMPOSE logs --no-log-prefix reconciler
check_summary "$(summary_of "$log")" 4 0

step "NetBox holds the inventory and the loopbacks"
[ "$(netbox_count '/api/dcim/devices/?role=spine')" = 2 ] || fail "NetBox does not have 2 spines"
[ "$(netbox_count '/api/dcim/devices/?role=leaf')" = 2 ] || fail "NetBox does not have 2 leaves"
echo "ok  2 spines and 2 leaves"
for entry in $NODES; do
  IFS=: read -r node asn loopback <<<"$entry"
  [ "$(netbox_count "/api/ipam/ip-addresses/?address=$loopback/32")" = 1 ] || fail "NetBox does not have $loopback/32 once"
  echo "ok  $loopback/32 recorded once"
done

step "The routers hold the configuration of the plan (gNMI Get with gnmic)"
for entry in $NODES; do
  IFS=: read -r node asn loopback <<<"$entry"
  expect "$node" config "$BGP/autonomous-system" "$asn"
  expect "$node" config "$BGP/router-id" "\"$loopback\""
  expect "$node" config "$BGP/afi-safi[afi-safi-name=ipv4-unicast]/admin-state" '"enable"'
  expect "$node" config "$IPV4/admin-state" '"enable"'
  expect "$node" config "$IPV4/address" "{\"address\":[{\"ip-prefix\":\"$loopback/32\"}]}"
  expect "$node" config "/network-instance[name=default]/interface[name=system0.0]" '{}'
done

step "The routers report the loopback and BGP as up"
for entry in $NODES; do
  IFS=: read -r node asn loopback <<<"$entry"
  expect_soon "$node" state "/interface[name=system0]/subinterface[index=0]/oper-state" '"up"'
  expect_soon "$node" state "/network-instance[name=default]/interface[name=system0.0]/oper-state" '"up"'
  expect_soon "$node" state "$BGP/oper-state" '"up"'
done

step "Second run, from docker compose: nothing to write"
before=$(last_changes)
echo "$before"
capture $COMPOSE run --rm -T reconciler
check_summary "$(summary_of "$log")" 0 4
[ "$(last_changes)" = "$before" ] || fail "a router was committed to: $(last_changes)"
echo "ok  no router has a new commit"

step "Third run, from a shell: nothing to write"
go build -o bin/reconciler ./cmd/reconciler
capture run_from_shell
check_summary "$(summary_of "$log")" 0 4
[ "$(last_changes)" = "$before" ] || fail "a router was committed to: $(last_changes)"
echo "ok  no router has a new commit"
for entry in $NODES; do
  IFS=: read -r node asn loopback <<<"$entry"
  [ "$(netbox_count "/api/ipam/ip-addresses/?address=$loopback/32")" = 1 ] || fail "NetBox has $loopback/32 more than once"
done
echo "ok  NetBox still has every loopback once"

step "The certificates of the routers are verified, unless the flag turns that off"
if log=$(run_from_shell GNMI_CA_FILE=); then
  echo "$log"
  fail "the reconciler accepted the routers without the CA of the lab"
fi
echo "$log"
[ "$(jq -R 'fromjson? | select(.msg == "node not reconciled" and (.error | contains("certificate signed by unknown authority"))) | .hostname' <<<"$log" | sort -u | wc -l)" = 4 ] ||
  fail "the reconciler did not refuse the certificate of every router"
echo "ok  without the CA the four routers are refused"
capture run_from_shell GNMI_CA_FILE= GNMI_TLS_SKIP_VERIFY=true
check_summary "$(summary_of "$log")" 0 4
[ "$(last_changes)" = "$before" ] || fail "a router was committed to: $(last_changes)"
echo "ok  no router has a new commit"

step "An ASN and a loopback address changed by hand on leaf2 are put back, and the other routers get no write"
gnmi leaf2 set \
  --update-path "$BGP/autonomous-system" --update-value 65999 \
  --delete "$IPV4/address[ip-prefix=10.0.0.102/32]" \
  --update-path "$IPV4/address[ip-prefix=10.0.0.199/32]" --update-value '{}' >/dev/null
expect leaf2 config "$BGP/autonomous-system" 65999
expect leaf2 config "$IPV4/address" '{"address":[{"ip-prefix":"10.0.0.199/32"}]}'
before=$(last_changes)
capture run_from_shell
check_summary "$(summary_of "$log")" 1 3
expect leaf2 config "$BGP/autonomous-system" 65102
expect leaf2 config "$IPV4/address" '{"address":[{"ip-prefix":"10.0.0.102/32"}]}'
[ "$(last_changes | grep -v '^leaf2 ')" = "$(grep -v '^leaf2 ' <<<"$before")" ] || fail "a router other than leaf2 was committed to"
[ "$(last_changes | grep '^leaf2 ')" != "$(grep '^leaf2 ' <<<"$before")" ] || fail "leaf2 has no new commit"
echo "ok  only leaf2 has a new commit"

step "Seeding again creates nothing"
capture $COMPOSE run --rm -T seed
jq -eR 'fromjson? | select(.msg == "inventory seeded") | .objects_created == 0' <<<"$log" >/dev/null || fail "the second seeding created objects"
echo "ok  no object created"

step "aico subscribes to the four routers"
deadline=$((SECONDS + 90))
until [ "$($COMPOSE logs --no-log-prefix aico | jq -R 'fromjson? | select(.msg == "watching BGP sessions") | .target' | sort -u | wc -l)" = 4 ]; do
  [ "$SECONDS" -lt "$deadline" ] || { $COMPOSE logs --no-log-prefix aico; fail "aico is not watching the four routers"; }
  sleep 2
done
echo "ok  aico is watching 4 routers"
$COMPOSE exec -T aico sh -c 'touch proposals/.writable && rm proposals/.writable' ||
  fail "aico cannot write to its proposals directory"
echo "ok  aico can write to its proposals directory"

step "The sensor and the advisor against the routers (go test -tags e2e)"
GNMI_USERNAME=$GNMI_USERNAME GNMI_PASSWORD=$GNMI_PASSWORD GNMI_CA_FILE=$PWD/$CA \
  go test -tags e2e -count=1 -v ./e2e/

step "The aico container saw the same session go down"
deadline=$((SECONDS + 30))
until $COMPOSE logs --no-log-prefix aico |
  jq -eR 'fromjson? | select(.msg == "BGP session lost" and .target == "spine1" and .peer == "192.168.11.1" and .state != "")' >/dev/null; do
  [ "$SECONDS" -lt "$deadline" ] || { $COMPOSE logs --no-log-prefix aico; fail "aico did not log the lost session"; }
  sleep 2
done
$COMPOSE logs --no-log-prefix aico | jq -cR 'fromjson? | select(.msg | startswith("BGP session"))'
echo "ok  aico logged the lost session"

step "The test left the routers as the reconciler wants them"
capture run_from_shell
check_summary "$(summary_of "$log")" 0 4

printf '\nAll checks passed.\n'
