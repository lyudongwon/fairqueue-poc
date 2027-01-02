"""How the configuration was changed during runs, and how people fared after each change of attack.

  python analysis/control.py SCENARIO ...      one line per run
switches: number of changes. wrong: decisions in the measured window where the configuration in use was not
the best one for the current attack (controller/model/labels.json), and the human p95 meanwhile.
recovery: seconds from a change of attack until the first-visitor p95 over 20 s is within 1.5 s
(and stays there for the next 10 s).
"""
import bisect
import csv
import glob
import json
import os
import sys

KINDS = {("rotating", "", ""): "mint", ("rotating", "1", ""): "walk", ("rotating", "1", "1"): "light"}


def p95(xs):
    xs = sorted(xs)
    i, f = divmod(.95 * (len(xs) - 1), 1)
    return xs[int(i)] * (1 - f) + xs[min(int(i) + 1, len(xs) - 1)] * f


def phases(d, meta, t0):
    """[(wall time, situation)]"""
    if os.path.exists(f"{d}/phases.json"):
        return [(p["wall"], {"cookie-farm": "farm"}.get(p["kind"], p["kind"])) for p in json.load(open(f"{d}/phases.json"))]
    g, c = meta["gateway_params"], meta["crawler"]
    return [(t0, {"none": "none", "cookie-farm": "farm", "mixed": "mixed"}.get(c) or KINDS[(c, g["walk"], g["light"])])]


def recovery(first, start, end):
    """Seconds after start until the first visitors are fine again; None if they never are."""
    at = [t for t, _ in first]
    ok = lambda a: (lambda w: len(w) >= 5 and p95(w) <= 1500)([x for _, x in first[bisect.bisect_left(at, a):bisect.bisect_left(at, a + 20)]])
    a = start
    while a + 30 <= end:
        if ok(a) and ok(a + 10):
            return round(a - start)
        a += 5
    return None


def main():
    labels = json.load(open("controller/model/labels.json")) if os.path.exists("controller/model/labels.json") else {}
    for s in sys.argv[1:]:
        for d in sorted(glob.glob(f"results/runs/{s}_*")):
            meta = json.load(open(f"{d}/meta.json"))
            rows = list(csv.DictReader(open(f"{d}/human.csv")))
            t0 = float(rows[0]["sched_wall"]) - float(rows[0]["sched_s"])
            end = t0 + meta["warmup_s"] + meta["duration_s"]
            dec = [json.loads(x) for x in open(f"{d}/control.jsonl")]
            dec = [x for x in dec if t0 <= x["ts"] / 1000 <= end]
            ph = phases(d, meta, t0)
            now = lambda t: [k for w, k in ph if w <= t][-1] if t >= ph[0][0] else ph[0][1]
            wrong = [x for x in dec if x["ts"] / 1000 >= t0 + meta["warmup_s"] and labels.get(now(x["ts"] / 1000), x["config"]) != x["config"]]
            bad = [float(r["latency_ms"]) for r in rows if any(x["ts"] / 1000 <= float(r["sched_wall"]) < x["ts"] / 1000 + 10 for x in wrong)]
            first = [(float(r["sched_wall"]), float(r["latency_ms"])) for r in rows if r["visitor"] == "first"]
            rec = [(k, recovery(first, w, ph[i + 1][0] if i + 1 < len(ph) else end)) for i, (w, k) in enumerate(ph)]
            used = {}
            for x in dec:
                used[x["config"]] = used.get(x["config"], 0) + 1
            print(f"{os.path.basename(d)[:28]:28s} switches {sum(x['switched'] for x in dec)} used {used} errors {sum(bool(x.get('error')) for x in dec)} "
                  f"wrong {len(wrong)}/{len(dec)} p95 then {round(p95(bad)) if bad else '-'} recovery {rec}")


if __name__ == "__main__":
    main()
