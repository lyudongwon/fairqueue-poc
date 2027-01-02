package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"math/bits"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Proof of work (POW=1). Only when the lane a visitor would join is crowded,
// the gateway answers with a 302 to the same URL carrying a challenge. Coming
// back with the answer puts that one request in front of its lane; coming back
// without it (the fq_ch cookie only) waits in the normal lane. Nobody is refused.
// A challenge is bound to the IP, expires, and counts once.
const (
	powCookie = "fq_pow" // nonce:answer
	chCookie  = "fq_ch"  // nonce
	powTTL    = 2 * time.Minute
)

type powGate struct {
	secret  []byte
	bits    int
	backlog int
	mu      sync.Mutex
	used    map[string]time.Time
}

func newPowGate(nbits, backlog int) *powGate {
	g := &powGate{secret: make([]byte, 32), bits: nbits, backlog: backlog, used: map[string]time.Time{}}
	if _, err := rand.Read(g.secret); err != nil {
		log.Fatal(err)
	}
	return g
}

func (g *powGate) sig(payload, ip string) string {
	m := hmac.New(sha256.New, g.secret)
	m.Write([]byte(payload + "|" + ip))
	return hex.EncodeToString(m.Sum(nil)[:12])
}

func (g *powGate) issue(ip string, now time.Time) string {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		log.Fatal(err)
	}
	p := hex.EncodeToString(raw) + "." + strconv.FormatInt(now.UnixMilli(), 10)
	return p + "." + g.sig(p, ip)
}

// spend accepts a nonce we issued to ip, once.
func (g *powGate) spend(nonce, ip string, now time.Time) bool {
	i := strings.LastIndexByte(nonce, '.')
	if i < 0 || !hmac.Equal([]byte(nonce[i+1:]), []byte(g.sig(nonce[:i], ip))) {
		return false
	}
	_, ts, _ := strings.Cut(nonce[:i], ".")
	t, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || now.Sub(time.UnixMilli(t)) > powTTL {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.used[nonce]; ok {
		return false
	}
	g.used[nonce] = now
	if len(g.used)%1024 == 0 {
		for n, at := range g.used {
			if now.Sub(at) > powTTL {
				delete(g.used, n)
			}
		}
	}
	return true
}

func solves(nonce, answer string, nbits int) bool {
	h := sha256.Sum256([]byte(nonce + ":" + answer))
	z := 0
	for _, b := range h {
		z += bits.LeadingZeros8(b)
		if b != 0 {
			break
		}
	}
	return z >= nbits
}

// check returns solved (front of the tier) or waited (came back without an answer).
func (g *powGate) check(r *http.Request, ip string, now time.Time) (solved, waited bool) {
	if c, err := r.Cookie(powCookie); err == nil {
		nonce, answer, _ := strings.Cut(c.Value, ":")
		if solves(nonce, answer, g.bits) && g.spend(nonce, ip, now) {
			return true, false
		}
	}
	if c, err := r.Cookie(chCookie); err == nil {
		return false, g.spend(c.Value, ip, now)
	}
	return false, false
}

const aheadHeader = "X-Fq-Challenge-Ahead"

// ahead attaches a challenge to a page that is being served. The browser can solve it while the
// visitor reads and keeps the answer for the first crowded lane it meets.
func (g *powGate) ahead(h http.Header, ip string, now time.Time) {
	h.Set(aheadHeader, fmt.Sprintf("%s;%d", g.issue(ip, now), g.bits))
}

func (g *powGate) challenge(w http.ResponseWriter, r *http.Request, ip string, now time.Time) {
	n := g.issue(ip, now)
	w.Header().Set("X-FQ-Challenge", fmt.Sprintf("%s;%d", n, g.bits))
	http.SetCookie(w, &http.Cookie{Name: chCookie, Value: n, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(powTTL.Seconds())})
	http.Redirect(w, r, r.URL.RequestURI(), http.StatusFound)
}
