"""Open-loop human simulator.

Arrivals are a Poisson process (RATE req/s total) scheduled up front, so a slow
response never delays the next send (no coordinated omission). Each arrival is
assigned to one of USERS virtual users; each user keeps its own cookie jar and
fixed X-Forwarded-For, and walks home -> src -> commits -> commit in a cycle.
Users are returning visitors: each gets its session cookie before t0 (prime()).
Latency is measured from the *scheduled* send time.
"""
import asyncio
import csv
import http.cookiejar
import os
import random
import re
import time

import httpx

from pow_client import pow_answer

BASE = os.environ.get("TARGET", "http://gateway:8080")
POOL = os.environ.get("POOL", "/app/urlpool")
RUN_DIR = os.environ["RUN_DIR"]
RATE = float(os.environ.get("RATE", "3"))
USERS = int(os.environ.get("USERS", "10"))
WARMUP = float(os.environ.get("WARMUP", "30"))
DURATION = float(os.environ.get("DURATION", "180"))
TIMEOUT = float(os.environ.get("HUMAN_TIMEOUT", "30"))
SEED = int(os.environ.get("SEED", "1"))
PRIME_URL = os.environ.get("PRIME_URL", "http://gitea:3000/")  # "" disables priming
REGISTER_URL = os.environ.get("REGISTER_URL", "")  # gateway /seen endpoint (fq modes only)
COOKIE_AGE_S = int(os.environ.get("HUMAN_COOKIE_AGE_S", "86400"))
COOKIELESS = os.environ.get("HUMAN_COOKIELESS", "") not in ("", "0")  # never store or send a cookie (first-visit users)
FIRSTVISIT = os.environ.get("HUMAN_FIRSTVISIT", "") not in ("", "0")  # every 4-step visit is a brand-new visitor with no cookie
KNOWN = int(os.environ.get("HUMAN_KNOWN", "0"))  # with FIRSTVISIT: the first KNOWN users are regulars with a registered cookie, the rest first-time visitors
KEEP = os.environ.get("HUMAN_KEEP", "1") not in ("", "0")  # first visitors keep cookies from any response; 0 = old behaviour (302 only)
POP = os.environ.get("HUMAN_POP", "")  # "" = old page choice; else % of page views that go to urlpool/popular.txt
SOLVE = os.environ.get("HUMAN_SOLVE", "1") not in ("", "0")  # solve the gateway's challenges (POW=1), taking 1-2 s each
ENTRY = os.environ.get("HUMAN_ENTRY", "")  # "" = every visitor starts at home; "random" = first visitors start on any page type (search links)
SID = "fq_sid"  # the gateway's bounce cookie (BOUNCE=1); handled by hand because the jar drops dotless hosts
CYCLE = ["home", "src", "commits", "commit"]
WALL_OFFSET = time.time() - time.monotonic()


def load(name):
    with open(os.path.join(POOL, f"{name}.txt")) as f:
        return f.read().split()


class User:
    def __init__(self, idx, rng, pools):
        self.idx, self.rng, self.pools, self.step = idx, rng, pools, 0
        self.sids = {}  # visitor generation -> {cookie name: value}, dropped with the visitor after its 4 pages
        self.client = httpx.AsyncClient(
            base_url=BASE, timeout=TIMEOUT, follow_redirects=False,
            limits=httpx.Limits(max_connections=None, max_keepalive_connections=50),
            headers={"X-Forwarded-For": f"10.0.0.{idx + 1}", "User-Agent": f"human-sim/{idx + 1}"})
        self.first = FIRSTVISIT and idx >= KNOWN
        self.ahead = {}  # visitor -> (answer cookie, solved at) or None while the browser is still solving
        self.solving = set()  # background tasks
        self.entry, self.start = random.Random(f"entry{SEED}-{idx}"), {}  # visitor -> where its visit starts
        if COOKIELESS or self.first:  # a human with no session cookie: indistinguishable from a cookieless crawler by identity
            self.client.cookies.jar.set_policy(http.cookiejar.DefaultCookiePolicy(allowed_domains=[]))

    def next_url(self):
        route = CYCLE[self.step % len(CYCLE)]
        gen = self.step // len(CYCLE)  # a new visitor every full cycle
        if ENTRY == "random" and self.first:
            route = CYCLE[(self.step + self.start.setdefault(gen, self.entry.randrange(len(CYCLE)))) % len(CYCLE)]
        self.step += 1
        if POP:
            if self.rng.random() * 100 < float(POP):
                return route, self.rng.choice(self.pools["popular"][route]), gen
            if route == "home":  # only one repo here: a unique query stands for the front page of another, unpopular repo
                return route, f"{self.pools['home'][0]}?u={self.rng.getrandbits(48):x}", gen
            return route, self.rng.choice(self.pools["tail"][route]), gen
        if route == "commits":
            return route, self.pools["commits"][0], gen  # page 1
        return route, self.rng.choice(self.pools[route]), gen


def sid_header(user, gen):
    if user.first and gen in user.sids:
        return {"Cookie": "; ".join(f"{k}={v}" for k, v in user.sids[gen].items())}
    return {}


def keep_cookies(user, gen, r, names):
    """Store the named cookies of this response for the rest of this visitor's pages."""
    got = False
    for name in names:
        m = re.search(name + r"=([^;]+)", ", ".join(r.headers.get_list("set-cookie")))
        if m:
            user.sids.setdefault(gen, {})[name] = m.group(1)
            got = True
    return got


def spare(user, who):
    """The answer this visitor's browser solved ahead, if any (POW_AHEAD=1)."""
    a = user.ahead.get(who)
    return a[0] if a and time.monotonic() - a[1] < 100 else ""


def solve_ahead(user, who, r):
    """A served page may carry a challenge: solve it in the background while the person reads."""
    ch = r.headers.get("x-fq-challenge-ahead")
    if not ch or not SOLVE or spare(user, who) or (who in user.ahead and user.ahead[who] is None):
        return

    async def solve():
        await asyncio.sleep(user.rng.uniform(1, 2))
        user.ahead[who] = (pow_answer(ch), time.monotonic())

    user.ahead[who] = None
    task = asyncio.create_task(solve())
    user.solving.add(task)
    task.add_done_callback(user.solving.discard)


async def fire(user, route, url, gen, sched, t0, rows):
    await asyncio.sleep(max(0.0, sched - time.monotonic()))
    send = time.monotonic()
    cookie_sent = bool(user.client.headers.get("Cookie")) or bool(user.first and user.sids.get(gen))
    status, size, err, hops, cache, solve_s, ahead = "", 0, "", 0, "", 0.0, False
    who = gen if user.first else "known"
    own = lambda: sid_header(user, gen).get("Cookie") or user.client.headers.get("Cookie")
    try:
        extra = spare(user, who)
        r = await user.client.get(url, headers={"Cookie": "; ".join(x for x in (own(), extra) if x)} if extra else sid_header(user, gen))
        while (user.first or r.headers.get("x-fq-challenge")) and r.status_code == 302 and hops < 4:  # bounce or challenge: ask again
            got = user.first and keep_cookies(user, gen, r, [SID])
            unused = extra if not r.headers.get("x-fq-challenge") else ""  # a bounce does not look at the answer
            extra, ch = unused, r.headers.get("x-fq-challenge", "")
            if ch:
                user.ahead.pop(who, None)
            if ch and SOLVE:
                solve_s = user.rng.uniform(1, 2)
                await asyncio.sleep(solve_s)
                extra = pow_answer(ch)
            elif ch:
                extra = "fq_ch=" + ch.split(";")[0]
            elif not got:
                break
            hops += 1
            r = await user.client.get(r.headers.get("location", url), headers={"Cookie": "; ".join(x for x in (own(), extra) if x)})
        if any(c.startswith("fq_pow=;") for c in r.headers.get_list("set-cookie")):  # the gateway used the answer
            user.ahead.pop(who, None)
            ahead = not solve_s
        if user.first and KEEP:
            keep_cookies(user, gen, r, [SID, "i_like_gitea"])
        status, size, cache = r.status_code, len(r.content), r.headers.get("x-fq-cache", "")
        solve_ahead(user, who, r)
    except httpx.TimeoutException:
        status, err = "timeout", "timeout"
    except httpx.HTTPError as e:
        status, err = "error", type(e).__name__
    end = time.monotonic()
    rows.append({
        "user": user.idx + 1, "visitor": "first" if user.first else "known", "route": route, "url": url,
        "phase": "warmup" if sched - t0 < WARMUP else "measure",
        "sched_s": round(sched - t0, 4), "sched_wall": round(sched + WALL_OFFSET, 4), "send_lag_ms": round((send - sched) * 1000, 2),
        "latency_ms": round((end - sched) * 1000, 2), "status": status, "bytes": size,
        "cookie_sent": cookie_sent, "error": err, "hops": hops, "popular": url in user.pools["popular_set"], "cache": cache, "solve_s": round(solve_s, 2), "ahead": ahead,
    })


async def register(c, u, session):
    if REGISTER_URL:  # fq modes: tell the gateway this session is long-established
        rr = await c.post(REGISTER_URL, params={"session": session, "age_s": COOKIE_AGE_S})
        if rr.status_code != 204:
            raise SystemExit(f"register failed for user {u.idx + 1}: {rr.status_code}")


async def prime(users):
    """Give each user a session cookie before t0 (returning visitors).

    Fetched straight from Gitea, not via the gateway, so the cookie is obtained
    the same way in every mode and never queues behind crawlers in anon-cap.
    """
    async with httpx.AsyncClient(timeout=TIMEOUT) as c:
        for u in users:
            c.cookies.clear()
            if KNOWN:  # with BOUNCE=1 the gateway's own cookie is the session
                r = await c.get(BASE + u.pools["home"][0], headers={"X-Forwarded-For": u.client.headers["X-Forwarded-For"]})
                m = re.search(SID + r"=([^;]+)", ", ".join(r.headers.get_list("set-cookie")))
                if r.status_code == 302 and m:
                    u.client.headers["Cookie"] = f"{SID}={m.group(1)}"
                    u.client.cookies.jar.set_policy(http.cookiejar.DefaultCookiePolicy(allowed_domains=[]))
                    await register(c, u, m.group(1).split(".")[0])
                    continue
                c.cookies.clear()
            r = await c.get(PRIME_URL)
            val = r.cookies.get("i_like_gitea")
            if not val:
                raise SystemExit(f"priming failed for user {u.idx + 1}: status {r.status_code}")
            # Pin it as a header and stop the jar from storing any other cookie, so the
            # user presents exactly this session on every request (the jar's host
            # matching for dotless names like "gateway" would otherwise drop it).
            u.client.headers["Cookie"] = f"i_like_gitea={val}"
            u.client.cookies.jar.set_policy(http.cookiejar.DefaultCookiePolicy(allowed_domains=[]))
            await register(c, u, val)


async def main():
    rng = random.Random(SEED)
    pools = {k: load(k) for k in ("home", "src", "commits", "commit")}
    popular = set(load("popular"))
    pools["popular_set"] = popular
    pools["popular"] = {k: [u for u in pools[k] if u in popular] for k in CYCLE}
    pools["tail"] = {k: [u for u in pools[k] if u not in popular] for k in CYCLE}
    users = [User(i, random.Random(SEED * 1000 + i), pools) for i in range(USERS)]
    if PRIME_URL and not COOKIELESS:
        await prime([u for u in users if not u.first])
    total = WARMUP + DURATION
    t0 = time.monotonic() + 0.5
    rows, tasks, t = [], [], 0.0
    while True:
        t += rng.expovariate(RATE)
        if t >= total:
            break
        u = users[rng.randrange(USERS)]
        route, url, gen = u.next_url()
        tasks.append(asyncio.create_task(fire(u, route, url, gen, t0 + t, t0, rows)))
    print(f"scheduled {len(tasks)} requests over {total:.0f}s", flush=True)
    await asyncio.gather(*tasks)
    for u in users:
        for task in list(u.solving):
            task.cancel()
        await u.client.aclose()
    rows.sort(key=lambda r: r["sched_s"])
    with open(os.path.join(RUN_DIR, "human.csv"), "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=rows[0].keys(), lineterminator="\n")
        w.writeheader()
        w.writerows(rows)
    m = [r for r in rows if r["phase"] == "measure"]
    fails = sum(1 for r in m if r["status"] != 200)
    print(f"done: {len(rows)} requests, measure={len(m)}, non-200={fails}", flush=True)


if __name__ == "__main__":
    asyncio.run(main())
