#!/bin/sh
# Stage 21 (EXPERIMENT_PLAN.md, step 3): POW_AHEAD=1, first change to the challenge. 3 reps, interleaved.
#   S66 S60 + POW_AHEAD   S67 same, crawler solves   S60 again (reps 4-6) as the comparison
#   S64 S60 with regulars not registered   S65_farm reps 4 and 5 (first 3 differed by more than 2x)
set -eu
cd "$(dirname "$0")/.."
. scripts/lanes.env
run() (
  for f in results/runs/${1}_*_r${2}_*/summary.json; do
    if [ -f "$f" ]; then echo "== skip $1 r$2"; return 0; fi
  done
  sh scripts/run.sh "$@" > /dev/null 2>&1 || echo "== run $1 r$2 exited with an error"
)
walk() { CRAWLER=rotating MINT=1 WALK=1 run ${1}_walk $2; }
farm() { CRAWLER=cookie-farm STICKY=1 run ${1}_farm $2; }
export CACHE=1 POW=1 KNOWN_VISITS=3 GRAD_EVERY=10
for rep in $(seq 1 ${REPS:-3}); do
  (export POW_AHEAD=1; CRAWLER=rotating MINT=1 run S66_mint $rep; walk S66 $rep; farm S66 $rep)
  walk S60 $((rep + 3)); farm S60 $((rep + 3))
  (export POW_AHEAD=1 CRAWLER_SOLVE=1; walk S67 $rep; farm S67 $rep)
  (export HUMAN_REGISTER=0; farm S64 $rep)
  if [ $rep -lt 3 ]; then (export CRAWLER_SOLVE=1; farm S65 $((rep + 3))); fi
done
echo "STEP3C RUNS DONE"
