// Command bermuda streams simulated µmux TES raw data to dastard as
// Resonator UDP packets.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/control"
	"github.com/NSLS-II-SST/bermuda/internal/gain"
	"github.com/NSLS-II-SST/bermuda/internal/stream"
)

const curveStepEV = 50

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfgPath := flag.String("config", "", "TOML config file (default: built-in defaults)")
	host := flag.String("host", "", "destination host (overrides config)")
	port := flag.Int("port", 0, "UDP port of source 0 (overrides config)")
	nchan := flag.Int("nchan", 0, "channels per source (overrides config)")
	rate := flag.Float64("rate", 0, "samples/s per channel (overrides config)")
	seed := flag.Int64("seed", 0, "RNG seed, 0 = time-based (overrides config)")
	pulseRate := flag.Float64("pulse-rate", 0, "pulses/s per channel, 0 = noise only (overrides config)")
	controlAddr := flag.String("control", "", "HTTP control listen address, e.g. :8080 (overrides control_addr; empty = none)")
	flag.Parse()

	cfg := config.Default()
	if *cfgPath != "" {
		var err error
		if cfg, err = config.Load(*cfgPath); err != nil {
			return err
		}
	}
	flag.Visit(func(f *flag.Flag) { // only flags given on the command line
		switch f.Name {
		case "host":
			cfg.Host = *host
		case "port":
			cfg.Port = *port
		case "nchan":
			cfg.NChan = *nchan
		case "rate":
			cfg.RateHz = *rate
		case "seed":
			cfg.Seed = *seed
		case "pulse-rate":
			cfg.PulseRateHz = *pulseRate
		case "control":
			cfg.ControlAddr = *controlAddr
		}
	})
	if err := cfg.Validate(); err != nil {
		return err
	}
	if cfg.Seed == 0 {
		cfg.Seed = time.Now().UnixNano()
	}

	curves, err := gain.PerChannel(cfg.Gain, cfg.NChan*cfg.NSource, rand.New(rand.NewPCG(uint64(cfg.Seed), 0x6761696e)))
	if err != nil {
		return fmt.Errorf("gain: %w", err)
	}
	eMin, eMax := stream.CheckEnergyRange(cfg)
	if err := gain.CheckAll(curves, eMin, eMax); err != nil {
		return fmt.Errorf("gain: %w", err)
	}

	report(os.Stdout, cfg, curves)
	if err := dumpCurves(cfg, curves, eMin, eMax); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var stats stream.Stats
	go status(ctx, cfg, &stats)
	ctl := stream.NewControl(cfg, curves)
	if cfg.ControlAddr != "" {
		srv := &http.Server{Addr: cfg.ControlAddr, Handler: control.Handler(ctl, &stats), ReadHeaderTimeout: 5 * time.Second}
		ln, err := net.Listen("tcp", cfg.ControlAddr)
		if err != nil {
			return fmt.Errorf("control: %w", err)
		}
		log.Printf("control: listening on %s", ln.Addr())
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("control: %v", err)
			}
		}()
		go func() {
			<-ctx.Done()
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srv.Shutdown(sctx)
		}()
	}
	return stream.Run(ctx, cfg, curves, ctl, nil, &stats)
}

// report prints the effective configuration, per-channel curves and the
// unwrap check result.
func report(w io.Writer, cfg config.Config, curves []gain.Curve) {
	fmt.Fprintf(w, "bermuda: seed %d (rerun with -seed %d to reproduce)\n", cfg.Seed, cfg.Seed)
	fmt.Fprintln(w, "# effective configuration")
	_ = toml.NewEncoder(w).Encode(cfg)
	fmt.Fprintln(w, "# channels")
	for i, c := range curves {
		s, local := i/cfg.NChan, i%cfg.NChan
		ch := cfg.FirstChan + s*(cfg.NChan+cfg.Gaps) + local
		fmt.Fprintf(w, "channel %d (source %d, port %d): %s\n", ch, s, cfg.Port+s, c.Describe())
	}
	switch err := stream.CheckUnwrap(cfg, curves); {
	case cfg.Encoding != "phase":
		fmt.Fprintf(w, "unwrap check: not applicable (encoding %q)\n", cfg.Encoding)
	case err == nil:
		fmt.Fprintln(w, "unwrap check: OK")
	default:
		fmt.Fprintf(w, "unwrap check: FAILED (unwrap_check = %q): %v\n", cfg.UnwrapCheck, err)
	}
	fmt.Fprintf(w, "streaming to %s:%d..%d\n", cfg.Host, cfg.Port, cfg.Port+cfg.NSource-1)
}

type curveDump struct {
	Index  int          `toml:"index"`
	Curve  string       `toml:"curve"`
	Points [][2]float64 `toml:"points"` // [eV, phi0]
}

// dumpCurves writes each channel's curve, sampled every 50 eV over
// [eMin, eMax] (plus eMax), as TOML [[channel]] tables to cfg.CurvesOut or
// stdout.
func dumpCurves(cfg config.Config, curves []gain.Curve, eMin, eMax float64) error {
	var d struct {
		Channel []curveDump `toml:"channel"`
	}
	for i, c := range curves {
		cd := curveDump{Index: i, Curve: c.Describe()}
		for e := eMin; e < eMax; e += curveStepEV {
			cd.Points = append(cd.Points, [2]float64{e, c.Height(e)})
		}
		cd.Points = append(cd.Points, [2]float64{eMax, c.Height(eMax)})
		d.Channel = append(d.Channel, cd)
	}
	w := io.Writer(os.Stdout)
	if cfg.CurvesOut != "" {
		f, err := os.Create(cfg.CurvesOut)
		if err != nil {
			return fmt.Errorf("curves_out: %w", err)
		}
		defer f.Close()
		w = f
	} else {
		fmt.Println("# per-channel gain curves (index = channel over all sources)")
	}
	if err := toml.NewEncoder(w).Encode(d); err != nil {
		return fmt.Errorf("curves_out: %w", err)
	}
	if cfg.CurvesOut != "" {
		fmt.Printf("gain curves written to %s\n", cfg.CurvesOut)
	}
	return nil
}

// status prints a status line every StatusEvery seconds from Stats deltas.
// The first line comes after at most 1 s, to confirm the stream is running.
func status(ctx context.Context, cfg config.Config, st *stream.Stats) {
	every := time.Duration(cfg.StatusEvery * float64(time.Second))
	t := time.NewTicker(min(every, time.Second))
	defer t.Stop()
	first := true
	last := time.Now()
	var lp, lu, lf, ld uint64
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			dt := now.Sub(last).Seconds()
			p, u, f, d := st.Packets.Load(), st.Pulses.Load(), st.Frames.Load(), st.Dropped.Load()
			line := fmt.Sprintf("%s packets/s=%.0f pulses/s=%.1f rate=%.0f Hz/chan dropped=%d behind=%v",
				now.Format(time.TimeOnly), float64(p-lp)/dt, float64(u-lu)/dt,
				float64(f-lf)/dt/float64(cfg.NSource), d-ld, st.Behind())
			if st.Behind() > 0 {
				line += " WARNING: behind schedule"
			}
			fmt.Println(line)
			last, lp, lu, lf, ld = now, p, u, f, d
			if first {
				t.Reset(every)
				first = false
			}
		}
	}
}
