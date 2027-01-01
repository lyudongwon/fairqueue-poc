package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type rig struct {
	t    *testing.T
	srv  *httptest.Server
	hits *atomic.Int64
	q    *fairQueue
	logs chan entry
}

func newRig(t *testing.T, q *fairQueue, c *pageCache, p *powGate, up http.HandlerFunc) *rig {
	hits := &atomic.Int64{}
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if up != nil {
			up(w, r)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: fmt.Sprint("g", hits.Load())})
		io.WriteString(w, "page "+r.URL.RequestURI())
	}))
	target, _ := url.Parse(u.URL)
	b := testBouncer()
	b.enabled, b.onMint = true, q.bind
	logs := make(chan entry, 1000)
	s := httptest.NewServer(newHandler("fq-cost-probation", target, q, b, c, p, logs))
	t.Cleanup(func() { s.Close(); u.Close() })
	return &rig{t, s, hits, q, logs}
}

func (r *rig) get(path, cookie string) *http.Response {
	req, _ := http.NewRequest("GET", r.srv.URL+path, nil)
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		r.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	resp.Body = io.NopCloser(strings.NewReader(string(b)))
	return resp
}

func cookieOf(resp *http.Response, name string) string {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return name + "=" + c.Value
		}
	}
	return ""
}

func lanes() *fairQueue {
	q := newFairQueue(4, time.Minute)
	q.newRoute, q.tiers, q.gradPages, q.ipBind = true, true, 1, true
	return q
}

func TestCacheStoresFromSecondRequestWithoutCookies(t *testing.T) {
	r := newRig(t, lanes(), newPageCache(1<<20, time.Minute), nil, nil)
	sid := cookieOf(r.get("/a/b", ""), sidCookie)
	if sid == "" {
		t.Fatal("first visit must be bounced with a cookie")
	}
	for i, want := range []string{"miss", "miss", "hit"} { // the bounced request must not count as a first request
		resp := r.get("/a/b", sid)
		if got := resp.Header.Get("X-FQ-Cache"); got != want {
			t.Fatalf("request %d: cache %q want %q", i, got, want)
		}
		if want == "hit" && cookieOf(resp, sessionCookie) != "" {
			t.Fatal("upstream Set-Cookie leaked from the cache")
		}
	}
	// a visitor without a cookie is served at once and still gets a cookie that counts as a visit
	resp := r.get("/a/b", "")
	sid2 := cookieOf(resp, sidCookie)
	if resp.StatusCode != 200 || sid2 == "" {
		t.Fatalf("status %d cookie %q", resp.StatusCode, sid2)
	}
	id, _, _ := strings.Cut(strings.TrimPrefix(sid2, sidCookie+"="), ".")
	if r.q.done[id] != 1 {
		t.Fatal("cached page not credited")
	}
	if r.hits.Load() != 2 {
		t.Fatalf("upstream hits %d want 2", r.hits.Load())
	}
}

func TestCacheSweepDoesNotEvict(t *testing.T) {
	c := newPageCache(100, time.Minute)
	now := time.Now()
	c.maxBody = 50
	c.want("pop")
	if !c.want("pop") {
		t.Fatal("second request should be stored")
	}
	c.put("pop", http.Header{"Set-Cookie": {"x=1"}}, make([]byte, 40), now)
	for i := 0; i < 1000; i++ {
		if c.want(fmt.Sprint("sweep", i)) {
			t.Fatal("a page asked once must not be stored")
		}
	}
	p := c.get("pop", now)
	if p == nil || p.header.Get("Set-Cookie") != "" {
		t.Fatal("popular page lost or stored with a cookie")
	}
	if c.get("pop", now.Add(2*time.Minute)) != nil || !c.want("pop") {
		t.Fatal("expired page must be fetched and stored again")
	}
	for i := 0; i < 5; i++ {
		c.put(fmt.Sprint("k", i), http.Header{}, make([]byte, 40), now)
	}
	if c.bytes > 100 || len(c.pages) != c.lru.Len() {
		t.Fatalf("bytes %d pages %d lru %d", c.bytes, len(c.pages), c.lru.Len())
	}
}

func TestCacheSkipsLoggedIn(t *testing.T) {
	c := newPageCache(1<<20, time.Minute)
	req := func(method, path, cookie string) *http.Request {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Cookie", cookie)
		return r
	}
	if !c.cacheable(req("GET", "/a/b", "i_like_gitea=u1")) {
		t.Fatal("anonymous session should be cacheable")
	}
	if c.cacheable(req("GET", "/a/b", "gitea_incredible=x")) || c.cacheable(req("POST", "/a/b", "")) {
		t.Fatal("remember-me or POST must bypass")
	}
	c.cacheable(req("POST", "/user/login", "i_like_gitea=u1"))
	if c.cacheable(req("GET", "/a/b", "i_like_gitea=u1")) {
		t.Fatal("a session that logged in must bypass")
	}
}

func TestReserveKeepsASlotForLightPages(t *testing.T) {
	q := newFairQueue(4, 0)
	q.reserve = 1
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan func(time.Duration), 10)
	for i := 0; i < 5; i++ {
		go func() {
			if rel, _, _ := q.admit(ctx, reqInfo{route: "compare"}); rel != nil {
				got <- rel
			}
		}()
	}
	var rels []func(time.Duration)
	for i := 0; i < 3; i++ {
		rels = append(rels, <-got)
	}
	time.Sleep(20 * time.Millisecond)
	if len(got) != 0 {
		t.Fatal("heavy requests took the reserved slot")
	}
	rel, st, _ := q.admit(ctx, reqInfo{route: "home"})
	if st != 0 {
		t.Fatal("light request refused")
	}
	rel(time.Millisecond)
	for _, f := range rels {
		f(time.Millisecond)
	}
	for i := 0; i < 2; i++ {
		(<-got)(time.Millisecond)
	}
	cancel()
	if q.free != 4 || q.inflightBig != 0 {
		t.Fatalf("free %d big %d", q.free, q.inflightBig)
	}
}

func answer(t *testing.T, ch string) string {
	nonce, n, _ := strings.Cut(ch, ";")
	var bits int
	fmt.Sscan(n, &bits)
	for i := 0; i < 1<<22; i++ {
		if solves(nonce, fmt.Sprint(i), bits) {
			return powCookie + "=" + nonce + ":" + fmt.Sprint(i)
		}
	}
	t.Fatal("no answer found")
	return ""
}

func TestPowOneAnswerOneRequest(t *testing.T) {
	g := newPowGate(8, 1)
	now := time.Now()
	n := g.issue("1.1.1.1", now)
	req := func(c string) *http.Request {
		r := httptest.NewRequest("GET", "/a/b", nil)
		r.Header.Set("Cookie", c)
		return r
	}
	a := answer(t, n+";8")
	if s, _ := g.check(req(a), "2.2.2.2", now); s {
		t.Fatal("answer accepted from another IP")
	}
	if s, _ := g.check(req(a), "1.1.1.1", now); !s {
		t.Fatal("right answer refused")
	}
	if s, _ := g.check(req(a), "1.1.1.1", now); s {
		t.Fatal("answer used twice")
	}
	old := g.issue("1.1.1.1", now.Add(-time.Hour))
	if s, _ := g.check(req(answer(t, old+";8")), "1.1.1.1", now); s {
		t.Fatal("expired challenge accepted")
	}
	w := chCookie + "=" + g.issue("1.1.1.1", now)
	if s, wait := g.check(req(w), "1.1.1.1", now); s || !wait {
		t.Fatal("coming back without an answer must be allowed to wait")
	}
	if s, wait := g.check(req("fq_pow=x:1; fq_ch=y"), "1.1.1.1", now); s || wait {
		t.Fatal("forged nonce accepted")
	}
}

func TestPowOnlyWhenCrowdedAndGoesFirst(t *testing.T) {
	q := lanes()
	q.free, q.slots = 1, 1
	block := make(chan bool)
	var order []string
	r := newRig(t, q, nil, newPowGate(8, 2), func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/commit/") {
			order = append(order, r.URL.Path)
			<-block
		}
	})
	sid := cookieOf(r.get("/a/b/commit/x", ""), sidCookie)
	done := make(chan *http.Response, 9)
	ask := func(p, c string) { go func() { done <- r.get(p, sid+c) }() }
	wait := func(f func() bool) {
		for i := 0; !f(); i++ {
			if i > 400 {
				t.Fatal("timed out")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waiting := func(n int) func() bool {
		return func() bool { q.mu.Lock(); defer q.mu.Unlock(); return q.waiting == n && q.free == 0 }
	}
	ask("/a/b/commit/0", "")
	wait(waiting(0))
	ask("/a/b/commit/1", "")
	wait(waiting(1))
	ask("/a/b/commit/2", "")
	wait(waiting(2))
	ch := r.get("/a/b/commit/3", sid)
	if ch.StatusCode != 302 || ch.Header.Get("X-FQ-Challenge") == "" {
		t.Fatalf("crowded lane should ask, got %d", ch.StatusCode)
	}
	ask("/a/b/commit/3", "; "+answer(t, ch.Header.Get("X-FQ-Challenge")))
	wait(waiting(3))
	for i := 0; i < 4; i++ {
		block <- true
		if resp := <-done; resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode)
		}
	}
	if got := strings.Join(order, " "); got != "/a/b/commit/0 /a/b/commit/3 /a/b/commit/1 /a/b/commit/2" {
		t.Fatal(got)
	}
}

func TestRegularNeedsSpreadOutUse(t *testing.T) {
	q := newFairQueue(4, time.Minute)
	q.knownVisits, q.knownBudget = 3, 1000
	t0 := time.Unix(1000000, 0)
	use := func(s string, sec int, c float64) { q.useLocked(s, c, t0.Add(time.Duration(sec)*time.Second)) }
	late := t0.Add(time.Hour)
	use("burst", 0, 100)
	use("burst", 1, 100)
	if q.regularLocked("burst", t0, late) {
		t.Fatal("one visit window made a regular")
	}
	for i := 0; i < 4; i++ {
		use("calm", i*10, 300)
		use("greedy", i*10, 1500)
	}
	if !q.regularLocked("calm", t0, late) || q.regularLocked("greedy", t0, late) {
		t.Fatal("calm should pass, greedy should not")
	}
	if q.regularLocked("calm2", t0, late) || q.regularLocked("calm", late, late) {
		t.Fatal("no history, or too young")
	}
	use("greedy", 100, 1500) // over budget, then a small request in the same window
	use("greedy", 101, 1)
	use("greedy", 110, 1)
	if q.hist["greedy"].good != 0 {
		t.Fatal("a window over budget counted as good")
	}
	use("calm", 200, 1500)
	if q.regularLocked("calm", t0, late) {
		t.Fatal("going over budget must cost the regular status")
	}
	q.register("old", time.Hour)
	use("old", 0, 9999)
	if !q.regularLocked("old", t0, late) {
		t.Fatal("registered session must be regular")
	}
}

func TestGradEverySlowsPromotion(t *testing.T) {
	q := newFairQueue(4, time.Minute)
	q.gradEvery, q.knownBudget = 10*time.Second, 1000
	t0 := time.Unix(1000000, 0)
	for _, s := range []string{"a", "b"} {
		q.useLocked(s, 1, t0)
	}
	now := t0.Add(time.Hour)
	if !q.regularLocked("a", t0, now) || q.regularLocked("b", t0, now.Add(5*time.Second)) || !q.regularLocked("b", t0, now.Add(11*time.Second)) {
		t.Fatal("want one promotion per 10 s")
	}
	if !q.regularLocked("a", t0, now.Add(12*time.Second)) {
		t.Fatal("a regular stays one")
	}
}

func TestSlotReturnedWhenClientLeavesMidBody(t *testing.T) {
	q := lanes()
	r := newRig(t, q, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 200; i++ {
			if _, err := w.Write(make([]byte, 64<<10)); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(time.Millisecond)
		}
	})
	sid := cookieOf(r.get("/a/b", ""), sidCookie)
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", r.srv.URL+"/a/b", nil)
	req.Header.Set("Cookie", sid)
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadFull(resp.Body, make([]byte, 1000))
	cancel()
	for i := 0; i < 400; i++ {
		q.mu.Lock()
		free := q.free
		q.mu.Unlock()
		if free == 4 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("slot leaked")
}
