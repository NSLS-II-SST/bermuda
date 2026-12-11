// Package control serves BERMUDA's HTTP/JSON control endpoint, through which
// the emission (total rate and lines) can be changed at runtime.
package control

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/stream"
)

type lineJSON struct {
	EnergyEV float64 `json:"energy_ev"`
	Weight   float64 `json:"weight"`
	SigmaEV  float64 `json:"sigma_ev"`
}

type emissionJSON struct {
	RateHz float64    `json:"rate_hz"`
	Lines  []lineJSON `json:"lines"`
}

func toJSON(e stream.Emission) emissionJSON {
	out := emissionJSON{RateHz: e.RateHz, Lines: make([]lineJSON, len(e.Lines))}
	for i, l := range e.Lines {
		out.Lines[i] = lineJSON{l.EnergyEV, l.Weight, l.SigmaEV}
	}
	return out
}

func (j emissionJSON) emission() stream.Emission {
	e := stream.Emission{RateHz: j.RateHz, Lines: make([]config.Line, len(j.Lines))}
	for i, l := range j.Lines {
		e.Lines[i] = config.Line{EnergyEV: l.EnergyEV, Weight: l.Weight, SigmaEV: l.SigmaEV}
	}
	return e
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

// Handler returns the control API:
//
//	GET /emission   current emission
//	PUT /emission   replace it; 400 for malformed JSON, 422 if rejected by ctl.Set
//	GET /status     stream counters
func Handler(ctl *stream.Control, stats *stream.Stats) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /emission", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, toJSON(ctl.Get()))
	})
	mux.HandleFunc("PUT /emission", func(w http.ResponseWriter, r *http.Request) {
		var in emissionJSON
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("bad JSON: %w", err))
			return
		}
		if dec.More() {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("bad JSON: trailing data"))
			return
		}
		e := in.emission()
		if err := ctl.Set(e); err != nil {
			log.Printf("control: rejected emission: %v", err)
			writeErr(w, http.StatusUnprocessableEntity, err)
			return
		}
		top := 0.0
		for _, l := range e.Lines {
			top = math.Max(top, l.EnergyEV)
		}
		log.Printf("control: emission rate=%g Hz nlines=%d max_energy=%g eV", e.RateHz, len(e.Lines), top)
		writeJSON(w, http.StatusOK, toJSON(ctl.Get()))
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"packets":  stats.Packets.Load(),
			"pulses":   stats.Pulses.Load(),
			"dropped":  stats.Dropped.Load(),
			"frames":   stats.Frames.Load(),
			"behind_s": stats.Behind().Seconds(),
		})
	})
	return mux
}
