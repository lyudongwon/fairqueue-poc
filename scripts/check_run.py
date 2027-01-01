"""Validity check of chapter 4 (EXPERIMENT_PLAN.md).

  python scripts/check_run.py [--ref RUN_DIR ...] [--slows-crawler] RUN_DIR ...

--ref            baseline runs with the same crawler (median work index is the reference)
--slows-crawler  the defence is meant to slow the crawler: low work is reported, not invalid
Recomputes the human numbers from human.csv. Exit 1 if any run is invalid.
"""
import argparse
import csv
import json
import os
import statistics
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "analysis"))
from summarize import lat_stats  # noqa: E402


def load(d, name):
    with open(os.path.join(d, name), encoding="utf-8") as f:
        return json.load(f)


def check(d, ref, slows):
    meta, s = load(d, "meta.json"), load(d, "summary.json")
    with open(os.path.join(d, "human.csv"), encoding="utf-8") as f:
        m = [r for r in csv.DictReader(f) if r["phase"] == "measure"]
    h = lat_stats(m)
    routes = {rt: lat_stats([r for r in m if r["route"] == rt])["p95_ms"] for rt in sorted({r["route"] for r in m})}
    bad, notes = [], []
    if meta["status"] != "ok":
        bad.append(f"status={meta['status']}")
    for k in ("p50_ms", "p95_ms", "fail_rate"):
        if h[k] != s["human"][k]:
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
            notes.append("no --ref: crawler work not compared")
        elif work < 0.7 * ref:
            (notes if slows else bad).append(f"crawler work {work} is {work / ref:.0%} of reference {ref}")
    print(f"{'INVALID' if bad else 'valid  '} {os.path.basename(os.path.normpath(d))}")
    print(f"   human p50={h['p50_ms']} p95={h['p95_ms']} fail={h['fail_rate']:.2%} n={h['n']} by route p95={routes}")
    print(f"   crawler work={work} status={st} gitea cpu={s.get('gitea', {}).get('cpu_pct_mean')}")
    for x in bad:
        print("   ! " + x)
    for x in notes:
        print("   - " + x)
    return not bad


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("runs", nargs="+")
    ap.add_argument("--ref", action="append", default=[])
    ap.add_argument("--slows-crawler", action="store_true")
    a = ap.parse_args()
    ref = statistics.median(load(d, "summary.json")["crawler_work_index"] for d in a.ref) if a.ref else None
    sys.exit(0 if all([check(d, ref, a.slows_crawler) for d in a.runs]) else 1)


if __name__ == "__main__":
    main()
