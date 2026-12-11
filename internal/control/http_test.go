package control

import (
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/gain"
	"github.com/NSLS-II-SST/bermuda/internal/stream"
)

func newServer(t *testing.T) (*httptest.Server, *stream.Control, *stream.Stats) {
	t.Helper()
	cfg := config.Default()
	curves, err := gain.PerChannel(cfg.Gain, cfg.NChan*cfg.NSource, rand.New(rand.NewPCG(1, 2)))
	if err != nil {
		t.Fatal(err)
	}
	ctl := stream.NewControl(cfg, curves)
	st := &stream.Stats{}
	srv := httptest.NewServer(Handler(ctl, st))
	t.Cleanup(srv.Close)
	return srv, ctl, st
}

func do(t *testing.T, method, url, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp, sb.String()
}

const good = `{"rate_hz": 80, "lines": [{"energy_ev": 525, "weight": 1, "sigma_ev": 0.5}]}`

func TestPutEmissionRoundTrip(t *testing.T) {
	srv, ctl, _ := newServer(t)
	resp, body := do(t, "PUT", srv.URL+"/emission", good)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	var got emissionJSON
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.RateHz != 80 || len(got.Lines) != 1 || got.Lines[0].EnergyEV != 525 || got.Lines[0].Weight != 1 || got.Lines[0].SigmaEV != 0.5 {
		t.Fatalf("PUT response %+v", got)
	}
	if e := ctl.Get(); e.RateHz != 80 || len(e.Lines) != 1 || e.Lines[0].EnergyEV != 525 {
		t.Fatalf("control state %+v", e)
	}
	_, body = do(t, "GET", srv.URL+"/emission", "")
	var again emissionJSON
	if err := json.Unmarshal([]byte(body), &again); err != nil {
		t.Fatal(err)
	}
	if again.RateHz != 80 || len(again.Lines) != 1 || again.Lines[0] != got.Lines[0] {
		t.Fatalf("GET %+v", again)
	}
}

func TestPutInvalidJSON(t *testing.T) {
	srv, ctl, _ := newServer(t)
	before := ctl.Get()
	for _, b := range []string{`{not json`, `{"rate_hz": "x"}`, `{"rate_hz": 1, "bogus": 2}`, ``} {
		resp, _ := do(t, "PUT", srv.URL+"/emission", b)
		if resp.StatusCode != 400 {
			t.Errorf("body %q: status %d, want 400", b, resp.StatusCode)
		}
	}
	if after := ctl.Get(); after.RateHz != before.RateHz || len(after.Lines) != len(before.Lines) {
		t.Fatal("state changed")
	}
}

func TestPutOutOfRange(t *testing.T) {
	srv, ctl, _ := newServer(t)
	before := ctl.Get()
	resp, body := do(t, "PUT", srv.URL+"/emission",
		`{"rate_hz": 80, "lines": [{"energy_ev": 5000, "weight": 1, "sigma_ev": 0.5}]}`)
	if resp.StatusCode != 422 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	_, gbody := do(t, "GET", srv.URL+"/emission", "")
	var got emissionJSON
	if err := json.Unmarshal([]byte(gbody), &got); err != nil {
		t.Fatal(err)
	}
	if got.RateHz != before.RateHz || len(got.Lines) != len(before.Lines) {
		t.Fatalf("state changed: %+v", got)
	}
}

func TestPutZeroRate(t *testing.T) {
	srv, ctl, _ := newServer(t)
	resp, body := do(t, "PUT", srv.URL+"/emission", `{"rate_hz": 0, "lines": []}`)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if e := ctl.Get(); e.RateHz != 0 || len(e.Lines) != 0 {
		t.Fatalf("%+v", e)
	}
	if !strings.Contains(body, `"lines":[]`) {
		t.Errorf("empty lines should encode as [], got %s", body)
	}
}

func TestStatus(t *testing.T) {
	srv, _, st := newServer(t)
	st.Packets.Store(7)
	st.Pulses.Store(3)
	st.Dropped.Store(1)
	st.Frames.Store(500)
	resp, body := do(t, "GET", srv.URL+"/status", "")
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var m map[string]float64
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"packets": 7, "pulses": 3, "dropped": 1, "frames": 500, "behind_s": 0}
	for k, v := range want {
		if got, ok := m[k]; !ok || got != v {
			t.Errorf("%s = %v (present %v), want %v", k, got, ok, v)
		}
	}
}
