"""median-of-reps table: tab.py S33 S34 ..."""
import json,glob,sys,statistics as st,os
def med(x): 
    x=[v for v in x if v is not None]; return st.median(x) if x else float('nan')
for s in sys.argv[1:]:
    D=[json.load(open(f)) for f in sorted(glob.glob(f"results/runs/{s}_*/summary.json"))]
    if not D: print(s,"none"); continue
    g=lambda f:[f(d) for d in D]
    v=lambda who:g(lambda d:d.get("human_by_visitor",{}).get(who,{}).get("p95_ms"))
    r=lambda who,rt:med(g(lambda d:d.get("human_by_visitor_route",{}).get(f"{who}/{rt}",{}).get("p95_ms")))
    fm=lambda x:f"{x/1000:5.2f}"
    print(f"{s:8} n={len(D)} first {fm(med(v('first')))} [{' '.join(fm(x) for x in v('first') if x)}] known {fm(med(v('known')))} [{' '.join(fm(x) for x in v('known') if x)}] fail% {[round(100*x,1) for x in g(lambda d:d['human']['fail_rate'])]} work {med(g(lambda d:d['crawler_work_index'])):.2f} cpu {med(g(lambda d:d['gitea']['cpu_pct_mean'])):.0f}")
    print("         first h/s/cs/c "+" ".join(fm(r('first',x)) for x in("home","src","commits","commit"))+" | known "+" ".join(fm(r('known',x)) for x in("home","src","commits","commit")), "| hit/miss p95", [(fm(d["human_by_cache"].get("hit",{}).get("p95_ms",float('nan'))),fm(d["human_by_cache"].get("miss",{}).get("p95_ms",float('nan')))) for d in D if "hit" in d.get("human_by_cache",{})], g(lambda d:d.get("crawler_client",{}).get("status")) [-1])
