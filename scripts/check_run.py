"""Validity check of chapter 4 (EXPERIMENT_PLAN.md).

  python scripts/check_run.py [--ref RUN_DIR ... | --baseline] [--slows-crawler] RUN_DIR ...

Pass the reps of one scenario together: their spread is checked too.
--baseline       these attack runs are themselves the reference (no work comparison possible)
--ref            baseline runs with the same crawler (median work index is the reference)
--slows-crawler  the defence is meant to slow the crawler: low work is reported, not invalid
Recomputes the human numbers from human.csv with its own percentile code. Exit 1 if any run is
invalid, or is an attack run with neither --ref nor --baseline.
"""
import argparse
import csv
import json
import os
import statistics
import sys

CRAWLER_KEYS = ("mint", "walk", "sticky", "light", "farm_size", "crawler_ips", "crawler_solve", "mixed", "shift")


def quantile(xs, p):
    """Linear interpolation between order statistics, written independently of analysis/summarize.py."""
    xs = sorted(xs)
    i, frac = divmod(p * (len(xs) - 1), 1)
    i = int(i)
    return round(xs[i] * (1 - frac) + xs[min(i + 1, len(xs) - 1)] * frac, 1)


def lat_stats(rows):
    xs = [float(r["latency_ms"]) for r in rows]
    return {"n": len(xs), "p50_ms": quantile(xs, .5), "p95_ms": quantile(xs, .95),
            "fail_rate": round(sum(r["status"] != "200" for r in rows) / len(rows), 4)}


def crawler_id(meta):
    gp = meta["gateway_params"]
    keys = [k for k in CRAWLER_KEYS if k not in ("mixed", "shift") or k == meta["crawler"]]
    return (meta["crawler"], meta["c"], *(str(gp.get(k) or ("100" if k == "farm_size" else "0")) for k in keys))


def load(d, name):
    with open(os.path.join(d, name), encoding="utf-8") as f:
        return json.load(f)


def check(d, ref, slows, baseline, p95s):
    meta, s = load(d, "meta.json"), load(d, "summary.json")
    with open(os.path.join(d, "human.csv"), encoding="utf-8") as f:
        m = [r for r in csv.DictReader(f) if r["phase"] == "measure"]
    h = lat_stats(m)
    routes = {rt: lat_stats([r for r in m if r["route"] == rt])["p95_ms"] for rt in sorted({r["route"] for r in m})}
    bad, notes = [], []
    if meta["status"] != "ok":
        bad.append(f"status={meta['status']}")
    for k in ("p50_ms", "p95_ms", "fail_rate"):
        if abs(h[k] - s["human"][k]) > 0.11:
            bad.append(f"summary {k}={s['human'][k]} but human.csv gives {h[k]}")
    if s["human_send_lag_p99_ms"] > 50:
        bad.append(f"send lag p99 {s['human_send_lag_p99_ms']} ms > 50")
    mem = s.get("gitea", {}).get("mem_peak_pct")
    if mem is None:
        bad.append("no gitea monitor data")
    elif mem > 90:
        bad.append(f"memory {mem}% > 90%")
    work, st = s["crawler_work_index"], {}
    if meta["crawler"] != "none":
        # what the crawler itself ended up with; requests cut off by the end of the run are not counted
        st = {k: v for k, v in s.get("crawler_client", {}).get("status", {}).items() if k != "cut"}
        n = sum(st.values())
        if not n:
            bad.append("no crawler responses")
        elif st.get("200", 0) < n / 2:
            bad.append(f"only {st.get('200', 0)}/{n} crawler responses are 200")
        if ref is None:
            (notes if baseline else bad).append("crawler work not compared with a reference")
        elif work < 0.7 * ref:
            (notes if slows else bad).append(f"crawler work {work} is {work / ref:.0%} of reference {ref}")
    print(f"{'INVALID' if bad else 'valid  '} {os.path.basename(os.path.normpath(d))}")
    print(f"   human p50={h['p50_ms']} p95={h['p95_ms']} fail={h['fail_rate']:.2%} n={h['n']} by route p95={routes}")
    print(f"   crawler work={work} status={st} gitea cpu={s.get('gitea', {}).get('cpu_pct_mean')}")
    for x in bad:
        print("   ! " + x)
    for x in notes:
        print("   - " + x)
    p95s.append(h["p95_ms"])
    return not bad


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("runs", nargs="+")
    ap.add_argument("--ref", action="append", default=[])
    ap.add_argument("--slows-crawler", action="store_true")
    ap.add_argument("--baseline", action="store_true")
    a = ap.parse_args()
    names = {load(d, "meta.json")["scenario"] for d in a.runs}
    if len(names) > 1:
        ap.error(f"one scenario at a time, got {sorted(names)} (--ref takes one directory each)")
    ref = statistics.median(load(d, "summary.json")["crawler_work_index"] for d in a.ref) if a.ref else None
    if a.ref:
        want, got = {crawler_id(load(d, "meta.json")) for d in a.runs}, {crawler_id(load(d, "meta.json")) for d in a.ref}
        if want != got:
            print(f"WARNING reference crawler differs: {got} vs {want}")
    p95s = []
    ok = all([check(d, ref, a.slows_crawler, a.baseline, p95s) for d in a.runs])
    if len(p95s) > 1:
        spread = max(p95s) / min(p95s)
        print(f"median p95={statistics.median(p95s)} spread={spread:.2f}x" + ("  -> run 2 more reps" if spread > 2 else ""))
    sys.exit(0 if ok else 1)


if __name__ == "__main__":
    main()
