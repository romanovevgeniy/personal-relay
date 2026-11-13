#!/bin/sh
set -eu
: "${RELAY_WORKER_IMAGE:=relay-desktop-worker:test}"
export RELAY_WORKER_IMAGE RELAY_TEST_ISOLATION=1
go test -count=1 -v ./internal/desktop/remote -run '^TestRecoveryOwnershipIntegration$'
exec go test -count=1 -v ./internal/desktop/runtime -run '^TestIsolationIntegration$'
