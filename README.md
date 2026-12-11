# BERMUDA

The Better Runtime Mutable Data Assembler: simulated µmux TES raw data for
dastard (Resonator UDP packets). A standalone rewrite (2026) that replaces
dastard's `cmd/bahama`; "mutable" because count rate and energy distribution
will be changeable while it runs.

## Build and test

Go comes from pixi (no system Go needed):

    pixi run test    # go test ./...
    pixi run vet
    pixi run build   # bin/bermuda
    pixi run bench

Packet encoding uses the `packets` package of dastard, pinned at
`github.com/usnistgov/dastard v0.3.10`, required in go.mod. Do not run `go mod tidy`
until code imports it, or the require is dropped.

Configuration is TOML over built-in defaults; see `configs/default.toml`.

## Running

    pixi run build
    bin/bermuda -config configs/default.toml [-host H] [-port P] [-nchan N] [-rate R] [-pulse-rate P] [-seed S] [-control ADDR]

Flags override the config file; `-pulse-rate 0` gives noise only (for noise
records). Source `s` (of `nsource`) is sent by UDP to
`host:port+s` and carries channels from `first_chan + s*(nchan+gaps)`.
BERMUDA prints a startup report (effective configuration including the seed
actually used, so `-seed` reproduces a run; each channel's gain curve; the
dastard unwrap safety check), writes the per-channel gain curves as TOML
`[[channel]]` tables (`index`, `curve`, `points = [[eV, phi0], ...]` every
50 eV) to `curves_out` or stdout, then streams in real time. A status line
(`packets/s pulses/s rate behind`) follows after 1 s, then every
`status_every` s. If generation falls behind schedule it says so on the
status line and catches up only the deficit (the schedule is anchored to the
start time). SIGINT/SIGTERM stop it cleanly with exit 0.

BERMUDA follows a restarted dastard: the target host is re-resolved every 2 s
and, when its address changes (e.g. the dastard container restarted with a
new IP), packets go to the new address and one line is logged
(`target dastard:4000 now 10.89.0.7:4000 (was 10.89.0.5:4000)`). If
resolution fails it keeps sending to the last good address and logs the
failure once per outage; until the first successful resolution nothing is
sent.

`unwrap_check = "error"` refuses to start when the largest pulse could be
mis-unwrapped by dastard; `"warn"` logs it and streams anyway.

## Runtime control

With `-control :8080` (or `control_addr = ":8080"`) BERMUDA serves an
HTTP/JSON endpoint to change the emission while streaming. Without it no
server is started. Each source picks up the latest state once per block.

    # total pulse rate (all channels, split equally) and emission lines
    curl -X PUT localhost:8080/emission -d \
      '{"rate_hz": 80, "lines": [{"energy_ev": 525, "weight": 1, "sigma_ev": 0.5}]}'
    curl localhost:8080/emission   # same shape as the PUT body
    curl localhost:8080/status     # {"packets","pulses","dropped","frames","behind_s"}

`sigma_ev` is the Gaussian sigma of the line in eV; weights are relative.
`rate_hz: 0` (with or without lines) is valid and gives noise only. A
malformed body gets 400; a body that fails validation (negative or
non-finite values, lines outside `[0, energy_max_ev]` once widened by 3
sigma and the detector FWHM, positive rate with no weight, gain curves not
monotonic or unwrap-safe) gets 422 with `{"error": ...}`. In both cases the
previous state is kept. The state starts at the config emission, so a
restarted BERMUDA must be re-sent its state by the client.

## Performance

`pixi run bench` (`BenchmarkChannelSecond`: one channel-second at 200 kHz,
generation + wrapped-phase encoding + packing in 10 ms blocks), on an
Intel i7-1185G7 (2026-12-11):

    BenchmarkChannelSecond-8   3284   1777495 ns/op   562.6 chan/core

That is **1.8 ms CPU per channel-second**, about 560 channels per core at
200 kHz for generation alone. The default 4 channels use about 0.7% of a
core for generation; measured end to end (including UDP sends),
`bin/bermuda` with the default config used 0.49 s CPU (0.36 user + 0.13 sys)
in 10 s, about 5% of one core. Recommended maximum: **250 channels per core**
at 200 kHz, leaving headroom for the UDP send path and scheduling jitter.
