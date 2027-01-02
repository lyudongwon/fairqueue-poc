"""The gateway's 10 s metrics (gateway/live.go), recomputed from a gateway log.

Used to get training data from runs made before the gateway could report them itself, and to
check the gateway: for runs that have control.jsonl both must agree (python controller/features.py RUN_DIR).
"""
import json
import os
import sys

NAMES = ["cookieless_share", "new_sessions_per_s", "ips_per_cookie", "heavy_share", "commit_share", "top_session_share", "waiting"]
HEAVY = ("blame", "compare")


def read_log(run_dir):
    with open(os.path.join(run_dir, "raw", "gateway.jsonl"), encoding="utf-8") as f:
        return [json.loads(line) for line in f]


def windows(log, ends, width_ms=10_000):
    """One row of metrics per window end (unix ms)."""
    first = {}
    for e in log:
        s = e.get("sess")
        if s and e["cookie"]:
            first[s] = min(first.get(s, e["ts"]), e["ts"])
    out = []
    for end in ends:
        start = end - width_ms
        rows = [e for e in log if start <= e["ts"] < end]
        pairs = {(e["sess"], e["ip"]) for e in rows if e["cookie"]}
        sess = {s for s, _ in pairs}
        used, total = {}, 0.0
        for e in log:
            if e["upstream_ms"] and start <= e["ts"] + e["wait_ms"] + e["upstream_ms"] < end:
                total += e["upstream_ms"]
                if e.get("sess"):
                    used[e["sess"]] = used.get(e["sess"], 0) + e["upstream_ms"]
        n = len(rows) or 1
        out.append({
            "ts": end, "requests": len(rows),
            "cookieless_share": sum(not e["cookie"] for e in rows) / n,
            "new_sessions_per_s": sum(start <= t < end for t in first.values()) / (width_ms / 1000),
            "ips_per_cookie": len(pairs) / len(sess) if sess else 0,
            "heavy_share": sum(e["route"] in HEAVY for e in rows) / n,
            "commit_share": sum(e["route"] == "commit" for e in rows) / n,
            "top_session_share": max(used.values(), default=0) / total if total else 0,
            "waiting": sum(e["ts"] <= end < e["ts"] + e["wait_ms"] for e in log),
        })
    return out


def main():
    for d in sys.argv[1:]:
        with open(os.path.join(d, "control.jsonl"), encoding="utf-8") as f:
            live = [json.loads(line) for line in f]
        mine = windows(read_log(d), [r["ts"] for r in live])
        print(d)
        for k in ["requests"] + NAMES:
            diff = max((abs(a[k] - b[k]) for a, b in zip(live, mine)), default=0)
            top = max((abs(a[k]) for a in live), default=0)
            print(f"  {k:20s} largest difference {diff:.3f} (largest value {top:.3f})")


if __name__ == "__main__":
    main()
