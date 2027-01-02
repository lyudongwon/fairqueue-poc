"""Crawler load: C closed-loop workers issuing random URLs from the real pools.

CRAWLER:
  naive     fixed XFF, no cookies
  rotating  random XFF per request (never inside 10.0.0.0/24, the human range), no cookies
  cookie-keeper  rotating XFF + ONE session cookie obtained once via the gateway, shared by all workers
  cookie-farm    rotating XFF + FARM_SIZE (100) cookies obtained up front via the gateway, round-robin per request
Cookies are sent as a fixed Cookie header; the jar never stores anything.
  mixed     a third of the workers each: mint, walk, cookie-farm (a cookie-refusing crawler does no work under BOUNCE=1)
  shift     all workers change kind during the run: SHIFT="mint@0,cookie-farm@90,walk@150" (seconds from start)
Kinds used inside mixed/shift also include mint (fresh IP + cookie per request) and walk (mint + one cheap page first).
On 429/503 a worker sleeps Retry-After (1 s) before its next request.
URL mix (see DECISIONS.md): commit 50 / blame 25 / src 15 / compare 10.
Each type's pool is shuffled once per run and consumed without replacement
(wraps around only if exhausted; wraps are counted).
"""
import asyncio
import csv
import http.cookiejar
import json
import os
import random
import re
import time

import httpx

from pow_client import pow_answer

BASE = os.environ.get("TARGET", "http://gateway:8080")
POOL = os.environ.get("POOL", "/app/urlpool")
RUN_DIR = os.environ["RUN_DIR"]
KIND = os.environ.get("CRAWLER", "rotating")
C = int(os.environ.get("C", "10"))
WARMUP = float(os.environ.get("WARMUP", "30"))
DURATION = float(os.environ.get("DURATION", "180"))
TIMEOUT = float(os.environ.get("CRAWLER_TIMEOUT", "30"))
SEED = int(os.environ.get("SEED", "1"))
MIX = {"commit": 50, "blame": 25, "src": 15, "compare": 10}
if os.environ.get("LIGHT"):  # only cheap-looking pages, no blame/compare
    MIX = {"commit": 50, "src": 15}
NAIVE_IP = "198.51.100.7"
COOKIE_KINDS = {"cookie-keeper": 1, "cookie-farm": int(os.environ.get("FARM_SIZE", "100"))}
COOKIE_URL = "/poc/redis"  # cheap page used only to obtain cookies
WALL_OFFSET = time.time() - time.monotonic()


class NoCookies(http.cookiejar.DefaultCookiePolicy):
    def set_ok(self, cookie, request):
        return False

    def return_ok(self, cookie, request):
        return False


class Pools:
    def __init__(self, rng):
        self.rng, self.urls, self.pos, self.wraps = rng, {}, {}, {}
        for t in MIX:
            with open(os.path.join(POOL, f"{t}.txt")) as f:
                u = f.read().split()
            rng.shuffle(u)
            self.urls[t], self.pos[t], self.wraps[t] = u, 0, 0
        self.types, self.weights = list(MIX), list(MIX.values())

    def next(self):
        t = self.rng.choices(self.types, self.weights)[0]
        if self.pos[t] >= len(self.urls[t]):
            self.pos[t], self.wraps[t] = 0, self.wraps[t] + 1
        u = self.urls[t][self.pos[t]]
        self.pos[t] += 1
        return t, u


CRAWLER_IPS = int(os.environ.get("CRAWLER_IPS", "0"))  # >0: crawler uses only this many distinct IPs
_IP_POOL = []


def rand_ip(rng):
    if CRAWLER_IPS > 0:
        if not _IP_POOL:
            r2 = random.Random(12345)
            _IP_POOL.extend(rand_ip_any(r2) for _ in range(CRAWLER_IPS))
        return rng.choice(_IP_POOL)
    return rand_ip_any(rng)


def rand_ip_any(rng):
    while True:
        a = rng.randint(11, 223)  # skips 0-10.x (incl. human 10.0.0.0/24) and multicast
        if a != 127:
            return f"{a}.{rng.randint(0, 255)}.{rng.randint(0, 255)}.{rng.randint(1, 254)}"


MIXED = os.environ.get("MIXED", "mint,walk,cookie-farm").split(",")
SHIFT = [(k, float(s)) for k, s in (p.split("@") for p in os.environ.get("SHIFT", "mint@0,cookie-farm@90,walk@150").split(","))]
KINDS = {"naive", "rotating", "mint", "walk", *COOKIE_KINDS}


def used_kinds():
    ks = MIXED if KIND == "mixed" else [k for k, _ in SHIFT] if KIND == "shift" else [KIND]
    for k in ks:
        if k not in KINDS:
            raise SystemExit(f"unknown CRAWLER kind {k}")
    return ks


def kind_now(i, t):
    """Kind of worker i at t seconds into the run."""
    if KIND == "mixed":
        return MIXED[i % len(MIXED)]
    if KIND == "shift":
        return [k for k, s in SHIFT if s <= t][-1]
    return KIND


class CookieRing:
    """Round-robin over the crawler's session cookies (empty => cookieless)."""

    def __init__(self, values):
        self.values, self.i = values, 0

    def next(self):
        if not self.values:
            return None
        v = self.values[self.i % len(self.values)]
        self.i += 1
        return v


IPOF = {}  # cookie -> IP it was issued to
MINT = bool(os.environ.get("MINT"))  # every request: fresh IP, take the bounce cookie, then ask again from that IP
WALK = bool(os.environ.get("WALK"))  # with MINT: read one cheap page first (a crawler that knows GRAD_PAGES)
STICKY = bool(os.environ.get("STICKY"))  # each cookie is always used from the IP it was issued to


async def obtain_cookies(client, n, rng):
    """Fetch n fresh sessions through the gateway (they queue in the anon pool like any first visit)."""
    out, attempts = [], 0
    while len(out) < n and attempts < n * 5:
        attempts += 1
        try:
            ip0 = rand_ip(rng)
            r = await client.get(COOKIE_URL, headers={"X-Forwarded-For": ip0})
        except httpx.HTTPError:
            continue
        m = re.search(r"fq_sid=([^;]+)", ", ".join(r.headers.get_list("set-cookie")))
        if m:  # gateway bounce (BOUNCE=1): the 302 itself carries the cookie
            out.append(f"fq_sid={m.group(1)}")
            IPOF[out[-1]] = ip0
            continue
        v = r.cookies.get("i_like_gitea")
        if r.status_code == 200 and v:
            out.append(f"i_like_gitea={v}")
            IPOF[out[-1]] = ip0
    if len(out) < n:
        raise SystemExit(f"obtained only {len(out)}/{n} cookies")
    return out


SOLVE = os.environ.get("CRAWLER_SOLVE", "") not in ("", "0")  # solve challenges, as slowly as a person's browser (1-2 s each)
FAST = os.environ.get("CRAWLER_SOLVE", "") == "fast"  # a native solver: milliseconds (12 bits), no limit
# seconds per challenge: a person's browser speed, or "native": a native solver (about 4x faster per core) against a
# challenge made hard enough to take a browser 1-2 s. The challenge itself stays at 12 bits; only the time is simulated.
SOLVE_S = (0.25, 0.5) if os.environ.get("CRAWLER_SOLVE", "") == "native" else (1, 2)
POW_CORES = asyncio.Semaphore(int(os.environ.get("CRAWLER_CORES", "4")))  # this many at the same time


async def work(rng, limit=10):
    """Time it takes this crawler to solve one challenge."""
    if not FAST:
        async with POW_CORES:
            await asyncio.sleep(min(rng.uniform(*SOLVE_S), limit))


AHEAD = {}  # cookie -> answer solved ahead, None while solving (POW_AHEAD=1)
TASKS = set()


def solve_ahead(r, cookie, rng):
    """A solving crawler that reuses its cookies also solves the challenges attached to served pages."""
    ch = r.headers.get("x-fq-challenge-ahead")
    if not (SOLVE and ch and cookie) or cookie in AHEAD or len(TASKS) >= 8:
        return

    async def solve():
        await work(rng)
        AHEAD[cookie] = pow_answer(ch)

    AHEAD[cookie] = None
    task = asyncio.create_task(solve())
    TASKS.add(task)
    task.add_done_callback(TASKS.discard)


async def fetch(client, url, headers, rng, deadline):
    """GET url; if the gateway asks for work, solve it or come back to wait."""
    left = lambda: max(0.1, deadline - time.monotonic())
    r = await asyncio.wait_for(client.get(url, headers=headers), timeout=left())
    ch = r.headers.get("x-fq-challenge")
    if r.status_code != 302 or not ch:
        return r
    if SOLVE:
        await work(rng, left())
        extra = pow_answer(ch)
    else:
        extra = "fq_ch=" + ch.split(";")[0]
    base = "; ".join(c for c in headers.get("Cookie", "").split("; ") if not c.startswith("fq_pow="))
    cookie = "; ".join(x for x in (base, extra) if x)
    return await asyncio.wait_for(client.get(url, headers={**headers, "Cookie": cookie}), timeout=left())


async def worker(i, client, pools, rng, t0, deadline, rows, rings):
    while time.monotonic() < deadline:
        route, url = pools.next()
        kind = kind_now(i, time.monotonic() - t0)
        ip = NAIVE_IP if kind == "naive" else rand_ip(rng)
        mint, walk = MINT or kind in ("mint", "walk"), WALK or kind == "walk"
        headers = {"X-Forwarded-For": ip}
        cookie = rings[kind].next() if kind in rings else None
        if cookie:
            headers["Cookie"] = cookie
            if STICKY:
                ip = headers["X-Forwarded-For"] = IPOF[cookie]
        start = time.monotonic()
        status = ""
        try:
            if cookie and AHEAD.get(cookie):  # one answer, one request; kept if the gateway did not need it
                spare = AHEAD.pop(cookie)
                r = await fetch(client, url, {**headers, "Cookie": f"{cookie}; {spare}"}, rng, deadline)
                if r.status_code == 200 and "fq_pow=;" not in ", ".join(r.headers.get_list("set-cookie")):
                    AHEAD.setdefault(cookie, spare)
            else:
                r = await fetch(client, url, headers, rng, deadline)
            solve_ahead(r, cookie, rng)
            m = re.search(r"fq_sid=([^;]+)", ", ".join(r.headers.get_list("set-cookie")))
            if mint and r.status_code == 302 and m:
                headers["Cookie"] = f"fq_sid={m.group(1)}"
                for u in ([COOKIE_URL, url] if walk else [url]):
                    r = await fetch(client, u, headers, rng, deadline)
            status = r.status_code
            await r.aclose()
            if status in (429, 503):  # honour Retry-After like a polite-enough crawler
                await asyncio.sleep(min(float(r.headers.get("Retry-After", "1")), max(0.0, deadline - time.monotonic())))
        except asyncio.TimeoutError:
            status = "cut"  # still in flight at run end
        except httpx.TimeoutException:
            status = "timeout"
        except httpx.HTTPError as e:
            status = f"error:{type(e).__name__}"
        end = time.monotonic()
        rows.append((round(start - t0, 3), round(start + WALL_OFFSET, 3), route, ip, status,
                     round((end - start) * 1000, 1), kind))


async def main():
    rng = random.Random(1000 + SEED)
    pools = Pools(rng)
    jar = http.cookiejar.CookieJar(policy=NoCookies())
    client = httpx.AsyncClient(
        base_url=BASE, timeout=TIMEOUT, cookies=jar, follow_redirects=False,
        limits=httpx.Limits(max_connections=C, max_keepalive_connections=C),
        headers={"User-Agent": f"crawler-sim/{KIND}"})
    t0 = time.monotonic()
    deadline = t0 + WARMUP + DURATION
    rings = {}
    for k in dict.fromkeys(used_kinds()):
        if k in COOKIE_KINDS:  # done inside warmup, before any load, counted against it
            rings[k] = CookieRing(await obtain_cookies(client, COOKIE_KINDS[k], rng))
            print(f"obtained {len(rings[k].values)} {k} cookies in {time.monotonic() - t0:.1f}s", flush=True)
    if KIND == "shift":
        with open(os.path.join(RUN_DIR, "phases.json"), "w") as f:
            json.dump([{"kind": k, "t_s": s, "wall": round(t0 + s + WALL_OFFSET, 3)} for k, s in SHIFT], f)
    rows = []
    await asyncio.gather(*(worker(i, client, pools, random.Random(rng.random()), t0, deadline, rows, rings)
                           for i in range(C)))
    await client.aclose()
    os.makedirs(os.path.join(RUN_DIR, "raw"), exist_ok=True)
    with open(os.path.join(RUN_DIR, "raw", "crawler.csv"), "w", newline="") as f:
        w = csv.writer(f, lineterminator="\n")
        w.writerow(["t_s", "start_wall", "route", "ip", "status", "latency_ms", "kind"])
        w.writerows(sorted(rows, key=lambda r: r[0]))
    ok = sum(1 for r in rows if r[4] == 200 and r[0] >= WARMUP)
    print(f"crawler {KIND} C={C}: {len(rows)} requests, measure 2xx={ok} ({ok / DURATION:.2f}/s), "
          f"wraps={pools.wraps}", flush=True)


if __name__ == "__main__":
    asyncio.run(main())
