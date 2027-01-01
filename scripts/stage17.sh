#!/bin/sh
# Stage 17 (EXPERIMENT_PLAN.md, step 1): where does the current gateway break?
#   S31 = farm of 100 cookies that outlived probation (PROBATION_S=5)
#   S32 = S26 settings against a crawler that accepts the cookie and comes back (MINT=1)
set -eu
cd "$(dirname "$0")/.."
export MODE=fq-cost-probation C=50
run() {
  for f in results/runs/${1}_*_r${2}_*/summary.json; do
    if [ -f "$f" ]; then echo "== skip $1 r$2"; return 0; fi
  done
  sh scripts/run.sh "$@" || true
}
for rep in $(seq 1 ${REPS:-3}); do
  CRAWLER=cookie-farm PROBATION_S=5 run S31 $rep
  CRAWLER=rotating MINT=1 BOUNCE=1 BOUNCE_ADAPTIVE=8 NEW_SPLIT=class ANON_SPLIT=class HUMAN_FIRSTVISIT=1 run S32 $rep
done
