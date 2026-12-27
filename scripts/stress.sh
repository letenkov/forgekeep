#!/bin/sh
# Run from the checkout root with a local Linux Go image. No network or bind mounts.
set -eu
image=${FORGEKEEP_STRESS_IMAGE:-golang:1.27.5-bookworm}
tar --format=ustar -cf - go.mod internal/*/*.go |
docker run --rm -i --pull=never --network none --read-only \
    --cap-drop ALL --security-opt no-new-privileges --user 1000:1000 \
    --cpus=2 --memory=2g --tmpfs /tmp:exec,size=1g \
    --tmpfs /forgekeep-faults:size=16m,mode=1777 \
    -e HOME=/tmp/home -e GOPATH=/tmp/go -e GOCACHE=/tmp/cache \
    -e GOPROXY=off -e GOTOOLCHAIN=local "$image" sh -ec '
        mkdir /tmp/home /tmp/project
        cd /tmp/project
        tar xf -
        go version
        git --version
        for pass in 1 2 3; do
            echo "Load run $pass"
            go test -tags stress -count=1 -timeout=10m -v -run "^TestStressLoad$" ./internal/vault
        done
        go test -race -tags stress -count=1 -timeout=3m -v -run "^TestStressRecovery$" ./internal/vault
    '
