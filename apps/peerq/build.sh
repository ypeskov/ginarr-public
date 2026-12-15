#!/usr/bin/env bash
# Builds bin/peerq for this host. Go lives in ~/sdk/go (no system package).
set -euo pipefail
cd "$(dirname "$0")"
export PATH="$HOME/sdk/go/bin:$PATH"
go test -count=1 ./...
# Version from git: the patch number grows with every commit to this directory.
n=$(git rev-list --count HEAD -- . ":(top).claude/peerq")
v="0.1.$n+$(git rev-parse --short=7 HEAD)"
[[ -z $(git status --porcelain -- .) ]] || v="$v.dirty"
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$v" -o bin/peerq .
echo "peerq $v"
ls -l bin/peerq
