# BAHAMA

Simulated µmux TES raw data for dastard (Resonator UDP packets). Standalone rewrite, 2026.

## Build and test

Go comes from pixi (no system Go needed):

    pixi run test    # go test ./...
    pixi run vet
    pixi run build   # bin/bahama
    pixi run bench

Packet encoding uses the `packets` package of dastard, pinned at
`github.com/usnistgov/dastard v0.3.10` (added to go.mod once code imports it).

Configuration is TOML over built-in defaults; see `configs/default.toml`.
