#!/bin/sh
# Stage 22 (EXPERIMENT_PLAN.md, step 4): configurations not measured yet, for the label table. 3 reps, interleaved.
#   S70 cache only, no attack   S71 full (= S66), no attack   S72 full without the regular-status rules
set -eu
cd "$(dirname "$0")/.."
. scripts/lanes.env
run() (
  for f in results/runs/${1}_*_r${2}_*/summary.json; do
    if [ -f "$f" ]; then echo "== skip $1 r$2"; return 0; fi
  done
  sh scripts/run.sh "$@" > /dev/null 2>&1 || echo "== run $1 r$2 exited with an error"
)
export CACHE=1
for rep in $(seq 1 ${REPS:-3}); do
  CRAWLER=none C=0 run S70_none $rep
  export POW=1 POW_AHEAD=1
  KNOWN_VISITS=3 GRAD_EVERY=10 CRAWLER=none C=0 run S71_none $rep
  CRAWLER=rotating MINT=1 run S72_mint $rep
  CRAWLER=rotating MINT=1 WALK=1 run S72_walk $rep
  CRAWLER=cookie-farm STICKY=1 run S72_farm $rep
  export POW= POW_AHEAD=
done
echo "STEP4A RUNS DONE"
