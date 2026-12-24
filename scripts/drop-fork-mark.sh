#!/bin/sh
# Upstream go refuses the fork mark go-toolchain writes, so drop it for a stock go step.
set -eu

if grep -q '^godebug requires-go-toolchain=' go.mod 2>/dev/null; then
	grep -v '^godebug requires-go-toolchain=' go.mod > go.mod.unmarked
	mv go.mod.unmarked go.mod
fi
