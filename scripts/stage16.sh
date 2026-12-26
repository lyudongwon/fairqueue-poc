#!/bin/sh
# Stage 16: page lanes against a crawler with a fresh IP and cookie per request (MINT), and one that also
# reads a cheap page first (WALK). S27 = before (one new pool), S28/S29 = lanes with first-time humans, S30 = known humans.
set -eu
cd "$(dirname "$0")/.."
export C=${C:-50} FQ_SLOTS=${FQ_SLOTS:-4} PROBATION_S=${PROBATION_S:-30} MODE=fq-cost-probation CRAWLER=rotating
export BOUNCE=1 IP_BIND=1 MINT=1 ANON_SPLIT= IP_SPLIT= NEW_ORDER=
run() {
  for f in results/runs/${1}_*_r${2}_*/summary.json; do
    if [ -f "$f" ]; then echo "== skip $1 r$2"; return 0; fi
  done
  sh scripts/run.sh "$@" || true
}
for rep in $(seq 1 ${REPS:-3}); do
  HUMAN_FIRSTVISIT=1 run S27 $rep
  HUMAN_FIRSTVISIT=1 NEW_SPLIT=route GRAD_PAGES=1 TIERS=1 run S28 $rep
  HUMAN_FIRSTVISIT=1 NEW_SPLIT=route GRAD_PAGES=1 TIERS=1 WALK=1 run S29 $rep
  BOUNCE_ADAPTIVE=1 NEW_SPLIT=route GRAD_PAGES=1 TIERS=1 WALK=1 run S30 $rep
done
python3 analysis/aggregate.py || true
