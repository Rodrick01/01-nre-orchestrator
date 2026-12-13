// Package e2e holds the tests that need the routers of topology.yaml running. They are
// built with the "e2e" tag only, so "go test ./..." does not try to reach a lab:
//
//	go test -tags e2e -count=1 -v ./e2e/
//
// The tests read the GNMI_* variables that the agents read. scripts/e2e.sh sets them and
// runs the tests after it has deployed the lab.
package e2e
