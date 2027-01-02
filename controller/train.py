"""Label table, if-rule thresholds and LightGBM model for the adaptive gateway (EXPERIMENT_PLAN.md, step 4).

  python controller/train.py            (from the repository root; needs results/runs/*/raw/gateway.jsonl)

RUNS lists, per situation, the scenarios that measured each configuration. The label of a situation is the
configuration that did best there, never the name of the crawler. Reps 1-2 train, rep 3 tests: a run is never
split. The LIGHT crawler, mixed and shift are not used here at all.
Writes controller/model/{labels.json,rules.json,model.txt,classes.json,report.json}.
"""
import collections
import glob
import json
import os
import re
import statistics

import lightgbm as lgb
import numpy as np

from features import NAMES, read_log, windows
from rules import rule

RUNS = {
    "none": {"base": "S34", "cache": "S70_none", "full": "S71_none"},
    "mint": {"base": "S52_mint", "cache": "S40_mint", "no-known": "S72_mint", "full": "S66_mint"},
    "walk": {"base": "S52_walk", "cache": "S40_walk", "no-known": "S72_walk", "full": "S66_walk"},
    "farm": {"base": "S52_farm", "cache": "S40_farm", "no-known": "S72_farm", "full": "S66_farm"},
}
OUT = "controller/model"


def runs_of(scenario):
    return sorted(d for d in glob.glob(f"results/runs/{scenario}_*") if re.match(re.escape(scenario) + r"_fq-", os.path.basename(d)))


def load(d, name):
    with open(os.path.join(d, name), encoding="utf-8") as f:
        return json.load(f)


def score(d):
    """How close the worst number of chapter 4 is to its limit (1 = at the limit, lower is better)."""
    s = load(d, "summary.json")
    v = s["human_by_visitor"]
    pages = [r["p95_ms"] for r in s["human_by_visitor_route"].values()]
    return max(v["first"]["p95_ms"] / 1500, v["known"]["p95_ms"] / 1500, max(pages) / 3000, s["human"]["fail_rate"] / .01)


def rows_of(d):
    log = read_log(d)
    t0 = min(e["ts"] for e in log if e["ip"].startswith("10.0.0."))
    t1 = max(e["ts"] for e in log)
    return windows(log, range(t0 + 10_000, t1, 10_000))


def main():
    table, labels, spread = {}, {}, {}
    for sit, arms in RUNS.items():
        scores = {a: [score(d) for d in runs_of(s)] for a, s in arms.items()}
        for a, xs in scores.items():
            if len(xs) < 3:
                raise SystemExit(f"{sit}/{a}: only {len(xs)} runs")
        table[sit] = {a: round(statistics.median(xs), 3) for a, xs in scores.items()}
        labels[sit] = min(table[sit], key=table[sit].get)
        best = scores[labels[sit]]  # configurations whose reps overlap with the best one's
        spread[sit] = [a for a, xs in scores.items() if min(xs) <= max(best)]
    print("score per situation:", json.dumps(table, indent=1), "\nlabels:", labels, "\nwithin noise of the best:", spread)

    data = []  # (rep, situation, metrics)
    for sit, arms in RUNS.items():
        for s in arms.values():
            for d in runs_of(s)[:3]:
                data += [(load(d, "meta.json")["rep"], sit, w) for w in rows_of(d)]
    train, test = [r for r in data if r[0] in (1, 2)], [r for r in data if r[0] not in (1, 2)]

    best = (-1, None)
    grid = {k: sorted({round(x, 3) for x in np.quantile([r[2][k] for r in train], np.linspace(0, 1, 25))})
            for k in ("waiting", "new_sessions_per_s", "cookieless_share")}
    for w in grid["waiting"]:
        for n in grid["new_sessions_per_s"]:
            for c in grid["cookieless_share"]:
                t = {"waiting": w, "new_sessions_per_s": n, "cookieless_share": c}
                hit = sum(rule(m, t) == sit for _, sit, m in train)
                if hit > best[0]:
                    best = (hit, t)
    thresholds = best[1]

    classes = sorted(set(labels.values()))
    x = lambda rows: np.array([[m[k] for k in NAMES] for _, _, m in rows])
    y = lambda rows: np.array([classes.index(labels[sit]) for _, sit, _ in rows])
    report = {"windows": {"train": len(train), "test": len(test)}, "labels": labels, "scores": table, "within_noise": spread,
              "thresholds": thresholds, "classes": classes}
    os.makedirs(OUT, exist_ok=True)
    acc = lambda rows, f: round(sum(f(m) == labels[sit] for _, sit, m in rows) / len(rows), 3)
    report["rules_accuracy"] = {"train": acc(train, lambda m: labels[rule(m, thresholds)]), "test": acc(test, lambda m: labels[rule(m, thresholds)])}
    if len(classes) > 1:
        n = collections.Counter(y(train))
        model = lgb.train({"objective": "multiclass", "num_class": len(classes), "num_leaves": 7, "min_data_in_leaf": 15,
                           "learning_rate": .05, "verbosity": -1, "seed": 1, "num_threads": 2, "deterministic": True},
                          lgb.Dataset(x(train), y(train), feature_name=NAMES, weight=[len(train) / n[c] for c in y(train)]), 120)
        model.save_model(f"{OUT}/model.txt")
        for name, rows in (("train", train), ("test", test)):
            p = model.predict(x(rows))
            report.setdefault("lgbm_accuracy", {})[name] = round(float((p.argmax(1) == y(rows)).mean()), 3)
        report["importance"] = dict(zip(NAMES, (float(v) for v in model.feature_importance("gain").round(1))))
    else:
        print("one configuration is best everywhere: there is nothing to learn")
    for name, obj in (("labels", labels), ("rules", thresholds), ("classes", classes), ("report", report)):
        with open(f"{OUT}/{name}.json", "w", encoding="utf-8", newline="\n") as f:
            json.dump(obj, f, indent=1)
    print(json.dumps({k: report[k] for k in report if k not in ("scores",)}, indent=1))


if __name__ == "__main__":
    main()
