package main

import (
	"bytes"
	"container/list"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Page cache for anonymous GETs (CACHE=1). A page is stored from its second
// request on: the first one only leaves its key in a ghost list, so a crawler
// that sweeps every page once cannot push popular pages out. Starts empty.
// Set-Cookie is never stored, and logged-in clients bypass the cache.
type pageCache struct {
	mu       sync.Mutex
	maxBytes int
	maxBody  int
	ttl      time.Duration
	bytes    int
	lru      *list.List // of *page, most recent first
	pages    map[string]*list.Element
	ghost    *list.List // of string, most recent first
	seen     map[string]*list.Element
	loggedIn map[string]bool // sessions that posted to the login form
}

type page struct {
	key    string
	header http.Header
	body   []byte
	stored time.Time
}

const ghostKeys = 50000

func newPageCache(maxBytes int, ttl time.Duration) *pageCache {
	return &pageCache{maxBytes: maxBytes, maxBody: maxBytes / 8, ttl: ttl, lru: list.New(), pages: map[string]*list.Element{},
		ghost: list.New(), seen: map[string]*list.Element{}, loggedIn: map[string]bool{}}
}

// login marks a session as logged in; its pages are private from then on.
func (c *pageCache) login(session string) {
	if session != "" {
		c.mu.Lock()
		c.loggedIn[session] = true
		c.mu.Unlock()
	}
}

func isLogin(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/user/")
}

func cacheKey(r *http.Request) string {
	return r.Header.Get("Accept-Encoding") + " " + r.URL.RequestURI()
}

// cacheable reports whether r may be answered from (and stored in) the cache.
func (c *pageCache) cacheable(r *http.Request) bool {
	if isLogin(r) {
		c.login(sessionOf(r))
	}
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Range") != "" || routeOf(r.URL.Path) == "other" {
		return false
	}
	for _, k := range r.Cookies() { // any cookie we do not know (remember-me, ...) may carry an identity
		switch k.Name {
		case sessionCookie, sidCookie, powCookie, chCookie, "lang", "redirect_to":
		default:
			return false
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.loggedIn[sessionOf(r)]
}

// get returns the stored page, if any.
func (c *pageCache) get(key string, now time.Time) *page {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.pages[key]; ok {
		p := el.Value.(*page)
		if now.Sub(p.stored) < c.ttl {
			c.lru.MoveToFront(el)
			return p
		}
		c.dropLocked(el)
		c.seenLocked(key) // it was popular enough before: store it again
	}
	return nil
}

// want counts a request that really goes to the upstream (not a bounce or a
// challenge, whose retry would look like a second request) and says whether
// its page should be stored.
func (c *pageCache) want(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seenLocked(key)
}

func (c *pageCache) seenLocked(key string) bool {
	if el, ok := c.seen[key]; ok {
		c.ghost.MoveToFront(el)
		return true
	}
	c.seen[key] = c.ghost.PushFront(key)
	if c.ghost.Len() > ghostKeys {
		old := c.ghost.Back()
		c.ghost.Remove(old)
		delete(c.seen, old.Value.(string))
	}
	return false
}

func (c *pageCache) dropLocked(el *list.Element) {
	p := el.Value.(*page)
	c.lru.Remove(el)
	delete(c.pages, p.key)
	c.bytes -= len(p.body)
}

func (c *pageCache) put(key string, h http.Header, body []byte, now time.Time) {
	if len(body) > c.maxBody {
		return
	}
	h = h.Clone()
	for _, k := range []string{"Set-Cookie", "Connection", "Transfer-Encoding", "Content-Length", "Date", "X-Fq-Cache", aheadHeader} {
		h.Del(k)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.pages[key]; ok {
		c.dropLocked(el)
	}
	c.pages[key] = c.lru.PushFront(&page{key: key, header: h, body: body, stored: now})
	c.bytes += len(body)
	for c.bytes > c.maxBytes {
		c.dropLocked(c.lru.Back())
	}
}

func (p *page) write(w http.ResponseWriter) {
	for k, v := range p.header {
		w.Header()[k] = v
	}
	w.Header().Set("X-FQ-Cache", "hit")
	w.WriteHeader(http.StatusOK)
	w.Write(p.body)
}

// teeWriter keeps a copy of a response body up to max bytes.
type teeWriter struct {
	http.ResponseWriter
	buf  bytes.Buffer
	max  int
	over bool
	err  bool
}

func (t *teeWriter) Write(b []byte) (int, error) {
	if !t.over {
		if t.over = t.buf.Len()+len(b) > t.max; t.over {
			t.buf = bytes.Buffer{}
		} else {
			t.buf.Write(b)
		}
	}
	n, err := t.ResponseWriter.Write(b)
	t.err = t.err || err != nil
	return n, err
}
func (t *teeWriter) Flush() {
	if f, ok := t.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
