#!/bin/sh
# Stage 18 (EXPERIMENT_PLAN.md, step 2): new baselines with the repaired load generator.
# Humans: 5 regulars + 5 first-time visitors who keep cookies, HUMAN_POP=50.
#   S33 no gateway policy, no crawler    S34 page lanes, no crawler
#   S35 lanes vs MINT    S36 lanes vs MINT+WALK    S37 lanes vs 100 cookies, each from its own IP
#   S38 lanes vs mixed   S39 lanes vs shift (tool check, 1 rep)
set -eu
cd "$(dirname "$0")/.."
. scripts/lanes.env
run() {
  for f in results/runs/${1}_*_r${2}_*/summary.json; do
    if [ -f "$f" ]; then echo "== skip $1 r$2"; return 0; fi
  done
  sh scripts/run.sh "$@" > /dev/null 2>&1 || echo "== run $1 r$2 exited with an error"
}
for rep in $(seq 1 ${REPS:-3}); do
  if [ $rep -le 2 ]; then
    MODE=none BOUNCE= CRAWLER=none C=0 run S33 $rep
    CRAWLER=none C=0 run S34 $rep
  fi
  CRAWLER=rotating MINT=1 run S35 $rep
  CRAWLER=rotating MINT=1 WALK=1 run S36 $rep
  CRAWLER=cookie-farm STICKY=1 run S37 $rep
done
CRAWLER=mixed STICKY=1 run S38 1
CRAWLER=shift STICKY=1 run S39 1
