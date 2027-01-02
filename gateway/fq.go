package main

import (
	"container/list"
	"context"
	"strings"
	"sync"
	"time"
)

// fairQueue is a cost-based fair queue over a fixed number of upstream slots.
// A freed slot goes to the waiting principal with the least accumulated
// upstream time (ms); within a principal, requests are FIFO (anonOrder "lifo"
// serves the newest waiter of an anonymous principal first instead).
//
// Principals: a session cookie is its own principal; cookieless requests
// share "anon". With probation > 0, sessions first seen less than probation
// ago all share "new" (their cost still accrues per session, and carries over
// when the session graduates to its own principal).
//
// Charging: a principal is charged an estimate at dispatch (its own mean
// upstream time so far, else the global mean, else defaultEstMs) and corrected
// to the actual time at release. Without this, requests still in flight
// would cost nothing and one principal could take every free slot at once.
const defaultEstMs = 100

type fqWaiter struct {
	ch        chan struct{}
	principal string
	est       float64
	seq       uint64
	heavy     bool // counts against heavyCap while in flight
	big       bool // blame/compare: may not use the reserved slots
	pow       bool // solved a challenge: front of its lane
}

type fairQueue struct {
	mu            sync.Mutex
	free          int
	probation     time.Duration
	oneLine       bool               // FQ_ORDER=fifo: no fair queueing, everybody waits in one line in order of arrival
	newLifo       bool               // NEW_ORDER=lifo: newest request first inside the probation pool(s)
	ipSplit       bool               // IP_SPLIT=1: anon and probation pools are further split per client IP
	newSplit      bool               // NEW_SPLIT=class: probation pool split into new:light / new:heavy
	anonSplit     string             // "", "route" or "class": how cookieless requests are grouped (see anonKey)
	anonOrder     string             // "" (FIFO) or "lifo": order inside an anonymous principal's queue
	heavyCap      int                // >0: at most this many anonymous heavy requests in flight (needs anonSplit)
	inflightHeavy int                // anonymous heavy requests currently holding a slot
	cost          map[string]float64 // principal -> charged ms
	sessCost      map[string]float64 // session -> actual ms
	sum, n        map[string]float64 // principal -> actual ms / completed requests
	gsum, gn      float64
	queues        map[string]*list.List // principal -> queue of *fqWaiter
	waiting       int
	seq           uint64
	firstSeen     map[string]time.Time
	ipBind        bool           // IP_BIND=1: a session only counts from the IP it was issued to; elsewhere it shares "moved"
	newRoute      bool           // NEW_SPLIT=route: first-visitor pool split per page type
	tiers         bool           // TIERS=1: known / walked-in / new each get an equal share first
	tier          map[string]int // principal -> 0 new, 1 walked in, 2 known
	tcost         [3]float64     // upstream ms charged per tier
	gradPages     int            // GRAD_PAGES=n: leave the first-visitor lanes after n served pages from the same IP
	done          map[string]int
	boundIP       map[string]string

	slots       int
	reserve     int // RESERVE_LIGHT=n: n slots only serve pages other than blame/compare
	inflightBig int

	// Regular status (KNOWN_VISITS=n, 0 = age alone): used in >= n separate windows
	// without ever spending more than knownBudget ms in one. Going over starts again.
	// GRAD_EVERY=s: at most one new regular per s seconds.
	knownVisits int
	knownWindow time.Duration
	knownBudget float64
	gradEvery   time.Duration
	lastGrad    time.Time
	hist        map[string]*history
}

type history struct {
	window  int64
	spent   float64
	good    int  // earlier windows within budget
	over    bool // this window went over budget
	regular bool // registered or promoted
	fixed   bool // registered from outside: never demoted
}

// useLocked adds one served request to the session's history (always: the rules may be switched on later).
func (q *fairQueue) useLocked(session string, a float64, now time.Time) {
	h := q.hist[session]
	if h == nil {
		h = &history{}
		q.hist[session] = h
	}
	w := now.UnixNano() / int64(q.knownWindow)
	if w != h.window {
		if h.spent > 0 && !h.over {
			h.good++
		}
		h.window, h.spent, h.over = w, 0, false
	}
	h.spent += a
	if h.spent > q.knownBudget { // start again, and lose regular status if it was earned
		h.good, h.over, h.regular = 0, true, h.fixed
	}
}

// regularLocked reports whether a session has left probation.
func (q *fairQueue) regularLocked(session string, firstSeen, now time.Time) bool {
	if now.Sub(firstSeen) < q.probation {
		return false
	}
	if q.knownVisits == 0 && q.gradEvery == 0 {
		return true
	}
	h := q.hist[session]
	if h == nil {
		return false
	}
	if h.regular {
		return true
	}
	if h.good < q.knownVisits || now.Sub(q.lastGrad) < q.gradEvery {
		return false
	}
	h.regular, q.lastGrad = true, now
	return true
}

// credit counts a page served from the cache as a visit.
func (q *fairQueue) credit(session string) {
	if session != "" {
		q.mu.Lock()
		q.done[session]++
		q.mu.Unlock()
	}
}

// crowded reports whether the lane this request would join has >= n waiting.
// Regulars are never asked to solve anything.
func (q *fairQueue) crowded(ri reqInfo, n int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	p, _ := q.principalLocked(ri.session, ri.route, ri.ip)
	l := q.queues[q.laneLocked(p)]
	return q.tier[p] != 2 && l != nil && l.Len() >= n
}

// anyCrowded reports whether some first-visitor lane has >= n waiting, unless the session is a regular.
func (q *fairQueue) anyCrowded(ri reqInfo, n int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if p, _ := q.principalLocked(ri.session, ri.route, ri.ip); q.tier[p] == 2 {
		return false
	}
	if q.oneLine {
		l := q.queues["line"]
		return l != nil && l.Len() >= n
	}
	for _, r := range routes {
		for _, pre := range []string{"new:", "walk:"} {
			if l := q.queues[pre+r.name]; l != nil && l.Len() >= n {
				return true
			}
		}
	}
	return false
}

// laneLocked is the queue that requests of principal p wait in.
func (q *fairQueue) laneLocked(p string) string {
	if q.oneLine {
		return "line"
	}
	return p
}

func (q *fairQueue) bigBlockedLocked() bool {
	return q.reserve > 0 && q.inflightBig >= q.slots-q.reserve
}

// anonKey names the principal of a cookieless request.
//
//	split ""      -> one shared "anon" (stage 7 behaviour)
//	split "route" -> one principal per route type ("anon:blame", "anon:home", ...)
//	split "class" -> two principals by expected cost: "anon:heavy" (blame, compare)
//	                 and "anon:light" (everything else)
//
// The split uses only the requested path, never who is asking.
func anonKey(split, route string) string {
	switch split {
	case "route":
		return "anon:" + route
	case "class":
		if isHeavyRoute(route) {
			return "anon:heavy"
		}
		return "anon:light"
	}
	return "anon"
}

// isHeavyRoute marks the route types whose requests cost an order of magnitude more
// than the rest (stage 1: blame ≈ 163 ms, compare ≈ 1544 ms median).
func isHeavyRoute(route string) bool { return route == "blame" || route == "compare" }

func newFairQueue(slots int, probation time.Duration) *fairQueue {
	return &fairQueue{
		free: slots, slots: slots, probation: probation, knownWindow: 10 * time.Second, hist: map[string]*history{},
		cost: map[string]float64{}, sessCost: map[string]float64{},
		sum: map[string]float64{}, n: map[string]float64{},
		queues: map[string]*list.List{}, firstSeen: map[string]time.Time{}, boundIP: map[string]string{}, done: map[string]int{}, tier: map[string]int{},
	}
}

func (q *fairQueue) register(session string, age time.Duration) {
	q.mu.Lock()
	q.firstSeen[session] = time.Now().Add(-age)
	q.hist[session] = &history{regular: true, fixed: true}
	q.mu.Unlock()
}

// bind remembers the IP a session was issued to (first call wins).
func (q *fairQueue) bind(session, ip string) {
	q.mu.Lock()
	if _, ok := q.boundIP[session]; !ok {
		q.boundIP[session] = ip
	}
	q.mu.Unlock()
}

// principalLocked returns the scheduling key and its log label.
func (q *fairQueue) principalLocked(session, route, ip string) (key, label string) {
	if session == "" {
		k := anonKey(q.anonSplit, route)
		if q.ipSplit {
			k += "@" + ip
		}
		return k, k
	}
	if q.ipBind {
		if b, ok := q.boundIP[session]; !ok {
			q.boundIP[session] = ip
		} else if b != ip {
			return "moved", "moved"
		}
	}
	fs, ok := q.firstSeen[session]
	if !ok {
		fs = time.Now()
		q.firstSeen[session] = fs
	}
	young := q.probation > 0 && !q.regularLocked(session, fs, time.Now())
	if young && !(q.gradPages > 0 && q.done[session] >= q.gradPages) {
		if q.newRoute { // NEW_SPLIT=route: first-time visitors queue per page type
			return "new:" + route, "new:" + route
		}
		if q.newSplit {
			k := "new:light"
			if isHeavyRoute(route) {
				k = "new:heavy"
			}
			if q.ipSplit {
				k += "@" + ip
			}
			return k, k
		}
		if q.ipSplit {
			return "new@" + ip, "new@" + ip
		}
		return "new", "new"
	}
	if q.tiers && young { // walked in: identity is still cheap to fake, so split by page type, not by session
		k := "walk:" + route
		q.tier[k] = 1
		return k, k
	}
	key = "s:" + session
	if q.probation > 0 && !young {
		q.tier[key] = 2
	} else {
		q.tier[key] = 1
	}
	if _, ok := q.cost[key]; !ok {
		q.cost[key] = q.sessCost[session] // graduation: keep what it already used
	}
	return key, "s:" + short(session)
}

// anonBacklog is the number of cookieless requests currently waiting.
func (q *fairQueue) anonBacklog() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for p, l := range q.queues {
		if strings.HasPrefix(p, "anon") {
			n += l.Len()
		}
	}
	return n
}

func (q *fairQueue) estimateLocked(p string) float64 {
	if q.n[p] > 0 {
		return q.sum[p] / q.n[p]
	}
	if q.gn > 0 {
		return q.gsum / q.gn
	}
	return defaultEstMs
}

func (q *fairQueue) heavyBlockedLocked() bool {
	return q.heavyCap > 0 && q.inflightHeavy >= q.heavyCap
}

func (q *fairQueue) admit(ctx context.Context, ri reqInfo) (func(time.Duration), int, string) {
	q.mu.Lock()
	p, label := q.principalLocked(ri.session, ri.route, ri.ip)
	big := isHeavyRoute(ri.route) // counted even without a reserve, so one can be set while running
	est := q.estimateLocked(p)
	heavy := q.heavyCap > 0 && ri.session == "" && isHeavyRoute(ri.route)
	if q.free > 0 && q.waiting == 0 && !(heavy && q.heavyBlockedLocked()) && !(big && q.bigBlockedLocked()) {
		q.free--
		if big {
			q.inflightBig++
		}
		if heavy {
			q.inflightHeavy++
		}
		q.cost[p] += est
		q.tcost[q.tier[p]] += est
		q.mu.Unlock()
		return q.releaser(p, ri.session, est, heavy, big), 0, label
	}
	q.seq++
	w := &fqWaiter{ch: make(chan struct{}), principal: p, est: est, seq: q.seq, heavy: heavy, big: big, pow: ri.pow}
	lane := q.laneLocked(p)
	l := q.queues[lane]
	if l == nil {
		l = list.New()
		q.queues[lane] = l
	}
	var el *list.Element
	if w.pow { // a solved challenge moves this request to the front of its own lane, behind earlier solvers
		at := l.Front()
		for at != nil && at.Value.(*fqWaiter).pow {
			at = at.Next()
		}
		if at != nil {
			el = l.InsertBefore(w, at)
		}
	}
	if el == nil {
		el = l.PushBack(w)
	}
	q.waiting++
	q.drainLocked() // a free slot may be waiting for an eligible request (heavy cap)
	q.mu.Unlock()

	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	status := 0
	select {
	case <-w.ch:
		return q.releaser(p, ri.session, est, heavy, big), 0, label
	case <-timer.C:
		status = 503
	case <-ctx.Done():
		status = 499
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	select {
	case <-w.ch: // granted while giving up: refund and pass the slot on
		q.cost[p] -= est
		q.tcost[q.tier[p]] -= est
		if heavy {
			q.inflightHeavy--
		}
		if big {
			q.inflightBig--
		}
		q.free++
		q.drainLocked()
	default:
		l.Remove(el)
		q.waiting--
	}
	return nil, status, label
}

func (q *fairQueue) releaser(p, session string, est float64, heavy, big bool) func(time.Duration) {
	return func(d time.Duration) {
		a := ms(d)
		q.mu.Lock()
		q.cost[p] += a - est
		q.tcost[q.tier[p]] += a - est
		if session != "" {
			q.sessCost[session] += a
			q.done[session]++
			q.useLocked(session, a, time.Now())
		}
		if big {
			q.inflightBig--
		}
		q.sum[p] += a
		q.n[p]++
		q.gsum += a
		q.gn++
		if heavy {
			q.inflightHeavy--
		}
		q.free++
		q.drainLocked()
		q.mu.Unlock()
	}
}

// headLocked is the waiter of l that would be served next within its principal.
func (q *fairQueue) headLocked(p string, l *list.List) *list.Element {
	if (q.anonOrder == "lifo" && strings.HasPrefix(p, "anon")) || (q.newLifo && strings.HasPrefix(p, "new")) {
		return l.Back()
	}
	return l.Front()
}

// drainLocked hands free slots to the cheapest eligible waiting principal
// (ties: oldest head-of-line request) until no slot or no eligible waiter is left.
// A heavy waiter is not eligible while the heavy cap is reached.
func (q *fairQueue) drainLocked() {
	for q.free > 0 {
		// an idle tier may not save up more than 2 s of credit
		m := max(q.tcost[0], q.tcost[1], q.tcost[2])
		for i := range q.tcost {
			q.tcost[i] = max(q.tcost[i], m-2000)
		}
		var bestL *list.List
		var bestEl *list.Element
		var bestW *fqWaiter
		for p, l := range q.queues {
			if l.Len() == 0 {
				continue
			}
			el := q.headLocked(p, l)
			w := el.Value.(*fqWaiter)
			if w.big && q.bigBlockedLocked() { // the reserved slot may still serve a lighter page further back
				for el = l.Front(); el != nil && el.Value.(*fqWaiter).big; el = el.Next() {
				}
				if el == nil {
					continue
				}
				w = el.Value.(*fqWaiter)
			}
			if w.heavy && q.heavyBlockedLocked() {
				continue
			}
			if q.tiers && bestW != nil && q.tier[p] != q.tier[bestW.principal] {
				if q.tcost[q.tier[p]] < q.tcost[q.tier[bestW.principal]] {
					bestL, bestEl, bestW = l, el, w
				}
				continue
			}
			if bestW == nil || q.cost[p] < q.cost[bestW.principal] ||
				(q.cost[p] == q.cost[bestW.principal] && w.seq < bestW.seq) {
				bestL, bestEl, bestW = l, el, w
			}
		}
		if bestW == nil {
			return
		}
		bestL.Remove(bestEl)
		q.waiting--
		q.free--
		if bestW.heavy {
			q.inflightHeavy++
		}
		if bestW.big {
			q.inflightBig++
		}
		q.cost[bestW.principal] += bestW.est
		q.tcost[q.tier[bestW.principal]] += bestW.est
		close(bestW.ch)
	}
}
