#!/bin/sh
# Stage 23 (EXPERIMENT_PLAN.md, step 3): checks asked for by the step 3 review. All use the S66 settings. 3 reps, interleaved.
#   S73 first visitors enter on any page type   S74 HUMAN_SOLVE=0, nobody solves   S75 regulars not registered
#   S76 solving farm that keeps unused answers  S77 crawler solves in milliseconds, without limit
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
export CACHE=1 POW=1 POW_AHEAD=1 KNOWN_VISITS=3 GRAD_EVERY=10
for rep in $(seq 1 ${REPS:-3}); do
  (export HUMAN_ENTRY=random; CRAWLER=rotating MINT=1 run S73_mint $rep; walk S73 $rep; farm S73 $rep)
  (export HUMAN_SOLVE=0; walk S74 $rep)
  (export HUMAN_REGISTER=0; farm S75 $rep)
  (export CRAWLER_SOLVE=1; farm S76 $rep)
  (export CRAWLER_SOLVE=fast; walk S77 $rep; farm S77 $rep)
done
echo "STEP3D RUNS DONE"
