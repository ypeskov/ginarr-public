#!/usr/bin/env bash
# Builds target/release/peerq for this host, like ../../peerq/build.sh does for
# the Go version. Rust lives in ~/.cargo (rustup), not a system package.
set -euo pipefail
cd "$(dirname "$0")"
export PATH="$HOME/.cargo/bin:$PATH"
cargo test -q
# Version from git: the patch number grows with every commit to this directory.
n=$(git rev-list --count HEAD -- . ":(top).claude/peerq-rs")
v="0.1.$n+$(git rev-parse --short=7 HEAD)"
[[ -z $(git status --porcelain -- .) ]] || v="$v.dirty"
PEERQ_VERSION="$v" cargo build -q --release
echo "peerq $v"
ls -l target/release/peerq
