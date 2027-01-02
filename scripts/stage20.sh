#!/bin/sh
# Stage 20 (EXPERIMENT_PLAN.md, step 3): all useful features together, then leave one out. 3 reps, interleaved.
#   S60 CACHE+POW+KNOWN_VISITS/GRAD_EVERY   S65 same, crawler solves   S64 same, regulars not registered
#   S61 without CACHE   S62 without POW   S63 without KNOWN_VISITS/GRAD_EVERY
# Plus reps 4 and 5 of S43_walk, whose 3 reps differed by more than 2x.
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
  CRAWLER=rotating MINT=1 run S60_mint $rep
  walk S60 $rep; farm S60 $rep
  CRAWLER=none C=0 run S60_none $rep
  (export CRAWLER_SOLVE=1; walk S65 $rep; farm S65 $rep)
  (export CACHE=; walk S61 $rep; farm S61 $rep)
  (export POW=; walk S62 $rep; farm S62 $rep)
  (export KNOWN_VISITS=0 GRAD_EVERY=0; walk S63 $rep; farm S63 $rep)
  (export HUMAN_REGISTER=0; farm S64 $rep)
done
export KNOWN_VISITS=0 GRAD_EVERY=0
for rep in 4 5; do (export CACHE= CRAWLER_SOLVE=1; walk S43 $rep); done
echo "STEP3B RUNS DONE"
