#!/bin/sh
# Stage 24 (EXPERIMENT_PLAN.md, step 4): S80 fixed (full), S81 if-rules, S82 LightGBM under the same conditions.
# Situations: none, walk, mixed, shift (mint, cookie-farm at 90 s, walk at 150 s), light (crawler nobody was tuned on). 3 reps, interleaved.
set -eu
cd "$(dirname "$0")/.."
. scripts/lanes.env
run() (
  for f in results/runs/${1}_*_r${2}_*/summary.json; do
    if [ -f "$f" ]; then echo "== skip $1 r$2"; return 0; fi
  done
  sh scripts/run.sh "$@" > /dev/null 2>&1 || echo "== run $1 r$2 exited with an error"
)
export FIXED_CONFIG=full
three() { # situation rep
  run S80_$1 $2
  CONTROLLER=rules run S81_$1 $2
  CONTROLLER=lgbm run S82_$1 $2
}
for rep in $(seq 1 ${REPS:-3}); do
  (export CRAWLER=none C=0; three none $rep)
  (export CRAWLER=rotating MINT=1 WALK=1; three walk $rep)
  (export CRAWLER=mixed STICKY=1; three mixed $rep)
  (export CRAWLER=shift STICKY=1; three shift $rep)
  (export CRAWLER=rotating MINT=1 WALK=1 LIGHT=1; three light $rep)
done
echo "STEP4B RUNS DONE"
