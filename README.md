# BAHAMA

Simulated µmux TES raw data for dastard (Resonator UDP packets). Standalone rewrite, 2026.

## Build and test

Go comes from pixi (no system Go needed):

    pixi run test    # go test ./...
    pixi run vet
    pixi run build   # bin/bahama
    pixi run bench

Packet encoding uses the `packets` package of dastard, pinned at
`github.com/usnistgov/dastard v0.3.10`, required in go.mod. Do not run `go mod tidy`
until code imports it, or the require is dropped.

Configuration is TOML over built-in defaults; see `configs/default.toml`.
