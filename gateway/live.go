package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// settings are the switches that can change while the gateway runs (POST :9090/config).
// The fair queue itself (slots, least used lane first) and the lane names never change here,
// so a change only affects requests that arrive later: whoever waits stays in the lane it joined,
// and every lane and session keeps the upstream time it has already used.
type settings struct {
	Cache         bool    `json:"cache"`
	Pow           bool    `json:"pow"`
	PowBacklog    int     `json:"pow_backlog"`
	PowAhead      bool    `json:"pow_ahead"` // also hand out challenges on served pages, to be solved while reading
	ReserveLight  int     `json:"reserve_light"`
	KnownVisits   int     `json:"known_visits"`
	KnownBudgetMs float64 `json:"known_budget_ms"`
	GradEveryS    int     `json:"grad_every_s"`
}

func (s settings) check(slots int) error {
	if s.PowBacklog < 1 || s.ReserveLight < 0 || s.ReserveLight >= slots || s.KnownVisits < 0 || s.KnownBudgetMs <= 0 || s.GradEveryS < 0 {
		return fmt.Errorf("bad settings: %+v", s)
	}
	return nil
}

// presets are the configurations a controller may choose from, by name.
//
//go:embed presets.json
var presetsJSON []byte

type control struct {
	mu      sync.Mutex // one change at a time
	cur     atomic.Pointer[settings]
	name    atomic.Value // string: preset in use, "" if set by hand
	q       *fairQueue
	presets map[string]settings
}

func newControl(q *fairQueue, s settings) *control {
	c := &control{q: q, presets: map[string]settings{}}
	if err := json.Unmarshal(presetsJSON, &c.presets); err != nil {
		log.Fatal("presets.json: ", err)
	}
	for n, p := range c.presets {
		if err := p.check(1 << 30); err != nil {
			log.Fatal(n, ": ", err)
		}
	}
	c.cur.Store(&s)
	c.name.Store("")
	return c
}

func (c *control) apply(s settings, name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.q != nil {
		if err := s.check(c.q.slots); err != nil {
			return err
		}
		c.q.configure(s)
	}
	c.cur.Store(&s)
	c.name.Store(name)
	return nil
}

// configure changes the queue's rules in place. Costs, histories and waiting requests stay.
func (q *fairQueue) configure(s settings) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.reserve = s.ReserveLight
	q.knownVisits = s.KnownVisits
	q.knownBudget = s.KnownBudgetMs
	q.gradEvery = time.Duration(s.GradEveryS) * time.Second
	q.drainLocked() // a smaller reserve may free somebody
}

func (q *fairQueue) waitingNow() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.waiting
}

// metrics describe the last window. They use only what the gateway sees, never who is a crawler.
type metrics struct {
	TS              int64   `json:"ts"` // end of the window, unix ms
	Requests        int     `json:"requests"`
	CookielessShare float64 `json:"cookieless_share"`
	NewSessionsPerS float64 `json:"new_sessions_per_s"` // sessions whose cookie came back for the first time
	IPsPerCookie    float64 `json:"ips_per_cookie"`
	HeavyShare      float64 `json:"heavy_share"`  // blame, compare
	CommitShare     float64 `json:"commit_share"` // commit pages
	TopSessionShare float64 `json:"top_session_share"`
	Waiting         int     `json:"waiting"`
}

// monitor collects one window. Requests count when they arrive, upstream time when it ends.
type monitor struct {
	mu                     sync.Mutex
	reqs, cookieless, newS int
	heavy, commit          int
	pairs                  map[[2]string]bool
	sess                   map[string]bool
	used                   map[string]float64
	total                  float64
	ever                   map[string]bool
}

func newMonitor() *monitor {
	m := &monitor{ever: map[string]bool{}}
	m.resetLocked()
	return m
}

func (m *monitor) resetLocked() {
	m.reqs, m.cookieless, m.newS, m.heavy, m.commit, m.total = 0, 0, 0, 0, 0, 0
	m.pairs, m.sess, m.used = map[[2]string]bool{}, map[string]bool{}, map[string]float64{}
}

func (m *monitor) arrive(e *entry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqs++
	if isHeavyRoute(e.Route) {
		m.heavy++
	}
	if e.Route == "commit" {
		m.commit++
	}
	if !e.Cookie {
		m.cookieless++
		return
	}
	if !m.ever[e.Sess] {
		m.ever[e.Sess] = true
		m.newS++
	}
	m.sess[e.Sess] = true
	m.pairs[[2]string{e.Sess, e.IP}] = true
}

func (m *monitor) served(sess string, upstreamMs float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.total += upstreamMs
	if sess != "" {
		m.used[sess] += upstreamMs
	}
}

func (m *monitor) snapshot(now time.Time, window time.Duration, waiting int) metrics {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := metrics{TS: now.UnixMilli(), Requests: m.reqs, NewSessionsPerS: float64(m.newS) / window.Seconds(), Waiting: waiting}
	if m.reqs > 0 {
		n := float64(m.reqs)
		s.CookielessShare, s.HeavyShare, s.CommitShare = float64(m.cookieless)/n, float64(m.heavy)/n, float64(m.commit)/n
	}
	if len(m.sess) > 0 {
		s.IPsPerCookie = float64(len(m.pairs)) / float64(len(m.sess))
	}
	if m.total > 0 {
		for _, v := range m.used {
			s.TopSessionShare = max(s.TopSessionShare, v/m.total)
		}
	}
	m.resetLocked()
	return s
}

// verdict is what the side service replies to a metrics POST.
type verdict struct {
	Config     string  `json:"config"`
	Confidence float64 `json:"confidence"`
}

// pilot asks the side service every window and switches after `need` equal votes in a row.
// No answer, an unknown name or a low confidence is a vote for the fixed configuration.
type pilot struct {
	ctl     *control
	fixed   string
	minConf float64
	need    int
	ask     func(metrics) (verdict, error)

	vote   string
	streak int
}

type decision struct {
	metrics
	Asked      string  `json:"asked,omitempty"` // what the service said
	Confidence float64 `json:"confidence"`
	Vote       string  `json:"vote,omitempty"`
	Streak     int     `json:"streak"`
	Config     string  `json:"config"` // in use after this step
	Switched   bool    `json:"switched"`
	Error      string  `json:"error,omitempty"`
}

func (p *pilot) step(m metrics) decision {
	d := decision{metrics: m}
	if p.ask != nil {
		vote := p.fixed
		a, err := p.ask(m)
		if err != nil {
			d.Error = err.Error()
		} else {
			d.Asked, d.Confidence = a.Config, a.Confidence
			if _, ok := p.ctl.presets[a.Config]; ok && a.Confidence >= p.minConf {
				vote = a.Config
			}
		}
		if vote == p.vote {
			p.streak++
		} else {
			p.vote, p.streak = vote, 1
		}
		d.Vote, d.Streak = vote, p.streak
		if p.streak >= p.need && vote != p.ctl.name.Load().(string) {
			if err := p.ctl.apply(p.ctl.presets[vote], vote); err != nil {
				d.Error = err.Error()
			} else {
				d.Switched = true
			}
		}
	}
	d.Config = p.ctl.name.Load().(string)
	return d
}

func askHTTP(url string) func(metrics) (verdict, error) {
	client := &http.Client{Timeout: time.Second}
	return func(m metrics) (a verdict, err error) {
		b, _ := json.Marshal(m)
		resp, err := client.Post(url, "application/json", bytes.NewReader(b))
		if err != nil {
			return a, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return a, fmt.Errorf("controller answered %d", resp.StatusCode)
		}
		return a, json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&a)
	}
}

// run reports one line of JSON per window until ctx ends.
func (p *pilot) run(ctx context.Context, mon *monitor, window time.Duration, out io.Writer) {
	enc := json.NewEncoder(out)
	tick := time.NewTicker(window)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if err := enc.Encode(p.step(mon.snapshot(now, window, p.ctl.q.waitingNow()))); err != nil {
				log.Print("control log: ", err)
			}
		}
	}
}

// startPilot reads CONTROL_LOG, CONTROLLER_URL, FIXED_CONFIG and MIN_CONFIDENCE.
func startPilot(ctx context.Context, ctl *control, mon *monitor) {
	p := &pilot{ctl: ctl, fixed: os.Getenv("FIXED_CONFIG"), need: 3, minConf: float64(envInt("MIN_CONFIDENCE_PCT", 60)) / 100}
	if p.fixed != "" {
		s, ok := ctl.presets[p.fixed]
		if !ok {
			log.Fatal("unknown FIXED_CONFIG ", p.fixed)
		}
		if err := ctl.apply(s, p.fixed); err != nil {
			log.Fatal(err)
		}
	}
	if u := os.Getenv("CONTROLLER_URL"); u != "" {
		if p.fixed == "" {
			log.Fatal("CONTROLLER_URL needs FIXED_CONFIG")
		}
		p.ask = askHTTP(u)
	}
	var out io.Writer = io.Discard
	if path := os.Getenv("CONTROL_LOG"); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			log.Fatal(err)
		}
		out = f
	}
	go p.run(ctx, mon, 10*time.Second, out)
}

// adminConfig serves GET and POST /config. POST takes {"preset": "name"} or any subset of the settings.
func (c *control) adminConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var name struct {
			Preset string `json:"preset"`
		}
		s := *c.cur.Load()
		if err = json.Unmarshal(body, &name); err == nil {
			if name.Preset != "" {
				p, ok := c.presets[name.Preset]
				if !ok {
					http.Error(w, "unknown preset", http.StatusBadRequest)
					return
				}
				s = p
			} else {
				err = json.Unmarshal(body, &s)
			}
		}
		if err == nil {
			err = c.apply(s, name.Preset)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"preset": c.name.Load(), "settings": c.cur.Load()})
}
