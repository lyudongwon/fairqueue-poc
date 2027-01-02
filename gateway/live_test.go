package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func laneQueue(slots int) *fairQueue {
	q := newFairQueue(slots, time.Hour)
	q.newRoute, q.tiers, q.gradPages, q.knownBudget = true, true, 1, 2000
	return q
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out: ", what)
}

// Changing the rules while people wait: used time carries over, and waiters finish in the lane they joined.
func TestConfigureKeepsCostsAndLanes(t *testing.T) {
	q := laneQueue(1)
	q.register("reg", 2*time.Hour)
	ctl := newControl(q, ctlBase())
	ctx := context.Background()

	rel, _, _ := q.admit(ctx, reqInfo{session: "reg", route: "src", ip: "1"})
	rel(700 * time.Millisecond)
	// an old session is a regular by age alone under the first rules
	q.mu.Lock()
	q.firstSeen["old"] = time.Now().Add(-2 * time.Hour)
	q.mu.Unlock()
	rel, _, p := q.admit(ctx, reqInfo{session: "old", route: "commit", ip: "2"})
	if p != "s:old" {
		t.Fatal("old should be a regular first, got ", p)
	}
	rel(900 * time.Millisecond)

	hold, _, _ := q.admit(ctx, reqInfo{session: "x", route: "home", ip: "3"}) // takes the only slot
	type got struct {
		who, lane string
		status    int
	}
	out := make(chan got, 3)
	enter := func(s, route, ip string) {
		n := q.waitingNow()
		go func() {
			rel, st, lane := q.admit(ctx, reqInfo{session: s, route: route, ip: ip})
			out <- got{s, lane, st}
			if rel != nil {
				rel(time.Millisecond)
			}
		}()
		waitFor(t, s+" queued", func() bool { return q.waitingNow() == n+1 })
	}
	enter("old", "commit", "2")
	enter("n1", "commit", "4")

	before := map[string]float64{}
	q.mu.Lock()
	for k, v := range q.cost {
		before[k] = v
	}
	sess := q.sessCost["old"]
	q.mu.Unlock()
	if err := ctl.apply(ctl.presets["full"], "full"); err != nil { // age alone no longer makes a regular
		t.Fatal(err)
	}
	q.mu.Lock()
	for k, v := range before {
		if q.cost[k] != v {
			t.Errorf("cost of %s changed from %v to %v", k, v, q.cost[k])
		}
	}
	if q.sessCost["old"] != sess || sess != 900 {
		t.Errorf("session cost %v, want 900", q.sessCost["old"])
	}
	if l := q.queues["s:old"]; l == nil || l.Len() != 1 {
		t.Error("the waiting request left its lane")
	}
	q.mu.Unlock()

	enter("old", "commit", "2") // arrives after the change: new rules
	hold(time.Millisecond)
	lanes := map[string]int{}
	for i := 0; i < 3; i++ {
		g := <-out
		if g.status != 0 {
			t.Fatalf("%s got %d", g.who, g.status)
		}
		lanes[g.who+" "+g.lane]++
	}
	if lanes["old s:old"] != 1 || lanes["old walk:commit"] != 1 || lanes["n1 new:commit"] != 1 {
		t.Fatal("lanes: ", lanes)
	}
	waitFor(t, "slots back", func() bool { q.mu.Lock(); defer q.mu.Unlock(); return q.free == 1 && q.waiting == 0 })

	// and back again: old is a regular once more, with everything it used so far
	if err := ctl.apply(ctlBase(), "base"); err != nil {
		t.Fatal(err)
	}
	rel, _, p = q.admit(ctx, reqInfo{session: "old", route: "commit", ip: "2"})
	rel(0)
	q.mu.Lock()
	defer q.mu.Unlock()
	if p != "s:old" || q.cost["s:old"] < 900 {
		t.Fatal("after switching back: ", p, q.cost["s:old"])
	}
}

func ctlBase() settings { return settings{PowBacklog: 8, KnownBudgetMs: 2000} }

// Reserving a slot while heavy pages are already running must count them.
func TestReserveSetWhileRunning(t *testing.T) {
	q := laneQueue(2)
	ctl := newControl(q, ctlBase())
	a, _, _ := q.admit(context.Background(), reqInfo{session: "a", route: "blame", ip: "1"})
	s := ctlBase()
	s.ReserveLight = 1
	if err := ctl.apply(s, ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, st, _ := q.admit(ctx, reqInfo{session: "b", route: "blame", ip: "2"}); st != 499 {
		t.Fatal("second heavy page should wait, got ", st)
	}
	b, st, _ := q.admit(context.Background(), reqInfo{session: "c", route: "home", ip: "3"})
	if st != 0 {
		t.Fatal("light page should pass, got ", st)
	}
	a(0)
	b(0)
	s.ReserveLight = 2
	if ctl.apply(s, "") == nil {
		t.Fatal("reserving every slot must be refused")
	}
}

func TestConfigEndpointAndLiveCache(t *testing.T) {
	hits := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; io.WriteString(w, "x") }))
	defer up.Close()
	target, _ := url.Parse(up.URL)
	q := laneQueue(4)
	b := testBouncer()
	b.enabled, b.onMint = true, q.bind
	ctl := newControl(q, ctlBase())
	logs := make(chan entry, 1000)
	srv := httptest.NewServer(newLiveHandler("m", target, q, b, newPageCache(1<<20, time.Minute), newPowGate(4, 8), ctl, newMonitor(), logs))
	defer srv.Close()
	admin := httptest.NewServer(http.HandlerFunc(ctl.adminConfig))
	defer admin.Close()
	r := &rig{t: t, srv: srv}
	sid := cookieOf(r.get("/o/r/", ""), sidCookie)
	for i := 0; i < 4; i++ {
		r.get("/o/r/", sid)
	}
	if hits != 4 {
		t.Fatal("cache off: every page goes upstream, got ", hits)
	}
	post := func(body string) int {
		resp, err := http.Post(admin.URL, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if post(`{"cache":true}`) != 200 || !ctl.cur.Load().Cache || ctl.cur.Load().PowBacklog != 8 {
		t.Fatal("partial change: ", *ctl.cur.Load())
	}
	for i := 0; i < 4; i++ {
		r.get("/o/r/", sid)
	}
	if hits != 6 {
		t.Fatal("cache on: stored from the second request, got ", hits)
	}
	if post(`{"preset":"nope"}`) != 400 || post(`{"pow_backlog":0}`) != 400 || post(`{`) != 400 {
		t.Fatal("bad changes must be refused")
	}
	if post(`{"preset":"base"}`) != 200 || ctl.cur.Load().Cache {
		t.Fatal("preset")
	}
	r.get("/o/r/", sid)
	if hits != 7 {
		t.Fatal("cache off again, got ", hits)
	}
}

func TestPilotNeedsThreeEqualVotes(t *testing.T) {
	ctl := newControl(laneQueue(4), ctlBase())
	ctl.apply(ctl.presets["full"], "full")
	var a verdict
	var err error
	p := &pilot{ctl: ctl, fixed: "full", need: 3, minConf: .6, ask: func(metrics) (verdict, error) { return a, err }}
	try := func(cfg string, conf float64, e error, want string, switched bool) {
		t.Helper()
		a, err = verdict{cfg, conf}, e
		if d := p.step(metrics{}); d.Config != want || d.Switched != switched {
			t.Fatalf("%+v, want %s switched=%v", d, want, switched)
		}
	}
	try("base", 1, nil, "full", false)
	try("base", 1, nil, "full", false)
	try("full", 1, nil, "full", false) // streak broken
	try("base", 1, nil, "full", false)
	try("base", 1, nil, "full", false)
	try("base", 1, nil, "base", true)
	try("base", 1, nil, "base", false)
	try("base", .5, nil, "base", false) // not sure enough: a vote for the fixed configuration
	try("nope", 1, nil, "base", false)  // unknown: same
	try("base", 1, errors.New("down"), "full", true)
}

func TestMonitorWindow(t *testing.T) {
	m := newMonitor()
	in := func(sess, ip, route string) { m.arrive(&entry{Cookie: sess != "", Sess: sess, IP: ip, Route: route}) }
	in("", "1", "home")
	in("a", "1", "home")
	in("a", "2", "commit")
	in("b", "3", "blame")
	m.served("a", 300)
	m.served("b", 100)
	s := m.snapshot(time.Now(), 10*time.Second, 7)
	if s.Requests != 4 || s.CookielessShare != .25 || s.NewSessionsPerS != .2 || s.IPsPerCookie != 1.5 || s.HeavyShare != .25 || s.CommitShare != .25 || s.TopSessionShare != .75 || s.Waiting != 7 {
		t.Fatalf("%+v", s)
	}
	in("a", "1", "home")
	if s = m.snapshot(time.Now(), 10*time.Second, 0); s.NewSessionsPerS != 0 || s.Requests != 1 {
		t.Fatalf("second window %+v", s)
	}
}

// A challenge handed out on a served page: kept while nothing is crowded, used once in a crowded lane.
func TestSolveAhead(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "x") }))
	defer up.Close()
	target, _ := url.Parse(up.URL)
	q := laneQueue(1)
	q.gradPages = 0
	b := testBouncer()
	b.enabled, b.onMint = true, q.bind
	s := settings{Cache: true, Pow: true, PowAhead: true, PowBacklog: 1, KnownBudgetMs: 2000}
	ctl := newControl(q, s)
	srv := httptest.NewServer(newLiveHandler("m", target, q, b, newPageCache(1<<20, time.Minute), newPowGate(4, 1), ctl, newMonitor(), make(chan entry, 1000)))
	defer srv.Close()
	r := &rig{t: t, srv: srv}
	sid := cookieOf(r.get("/o/r/", ""), sidCookie)
	r.get("/o/r/", sid)
	if h := r.get("/o/r/", sid).Header.Get(aheadHeader); h != "" {
		t.Fatal("nothing is crowded, but got ", h)
	}

	hold, _, _ := q.admit(context.Background(), reqInfo{session: "h", route: "home", ip: "9"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.admit(ctx, reqInfo{session: "w", route: "commit", ip: "8"}); close(done) }()
	waitFor(t, "crowd", func() bool { return q.waitingNow() == 1 })
	h := r.get("/o/r/", sid).Header.Get(aheadHeader) // cached page, served at once
	if h == "" {
		t.Fatal("no challenge attached while a lane is crowded")
	}
	nonce, _, _ := strings.Cut(h, ";")
	ans := ""
	for i := 0; ; i++ {
		if ans = strings.Repeat("a", i); solves(nonce, ans, 4) {
			break
		}
	}
	pow := powCookie + "=" + nonce + ":" + ans
	if resp := r.get("/o/r/", sid+"; "+pow); cookieOf(resp, powCookie) != "" {
		t.Fatal("a page from the cache must not use up the answer")
	}
	res := make(chan *http.Response, 1)
	go func() { res <- r.get("/o/r/commit/1", sid+"; "+pow) }()
	waitFor(t, "solver queued", func() bool { return q.waitingNow() == 2 })
	q.mu.Lock()
	if !q.queues["new:commit"].Front().Value.(*fqWaiter).pow {
		t.Error("the solved request should be in front")
	}
	q.mu.Unlock()
	hold(0)
	resp := <-res
	if resp.StatusCode != 200 || !strings.Contains(strings.Join(resp.Header.Values("Set-Cookie"), ","), powCookie+"=;") {
		t.Fatal("spent answer should be cleared: ", resp.StatusCode, resp.Header)
	}
	<-done
	cancel()
}

// FQ_ORDER=fifo: used time and lanes no longer matter, only the order of arrival (and a solved challenge).
func TestOneLineIgnoresCost(t *testing.T) {
	for _, one := range []bool{false, true} {
		q := laneQueue(1)
		q.oneLine = one
		q.register("heavy", 2*time.Hour)
		q.register("light", 2*time.Hour)
		rel, _, _ := q.admit(context.Background(), reqInfo{session: "heavy", route: "src", ip: "1"})
		rel(5 * time.Second)
		hold, _, _ := q.admit(context.Background(), reqInfo{session: "x", route: "src", ip: "3"})
		order := make(chan string, 4)
		for i, w := range []reqInfo{{session: "heavy", route: "src", ip: "1"}, {session: "light", route: "src", ip: "2"},
			{session: "new1", route: "commit", ip: "4"}, {session: "new2", route: "commit", ip: "5", pow: true}} {
			go func() {
				rel, _, _ := q.admit(context.Background(), w)
				order <- w.session
				rel(0)
			}()
			waitFor(t, w.session, func() bool { return q.waitingNow() == i+1 })
		}
		q.mu.Lock()
		if n := len(q.queues); one && n != 1 {
			t.Error("lanes: ", n)
		}
		q.mu.Unlock()
		if !q.crowded(reqInfo{session: "new3", route: "home", ip: "6"}, 4) == one {
			t.Error("crowded must look at the line a request would join")
		}
		if q.crowded(reqInfo{session: "light", route: "home", ip: "2"}, 1) && one {
			t.Error("regulars are still never challenged")
		}
		hold(0)
		got := ""
		for range 4 {
			got += <-order + " "
		}
		if one && got != "new2 heavy light new1 " {
			t.Error("one line: ", got)
		}
		if !one && strings.Index(got, "light") > strings.Index(got, "heavy") {
			t.Error("fair queue: ", got)
		}
	}
}
