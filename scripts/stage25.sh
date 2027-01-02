#!/bin/sh
# Stage 25: S66 without fair queueing (asked for by the user). S90 = S66 settings + FQ_ORDER=fifo:
# one line in order of arrival (solved challenges still go to the front), 4 at a time; cache, challenge and regular status stay on. 3 reps.
set -eu
cd "$(dirname "$0")/.."
. scripts/lanes.env
run() (
  for f in results/runs/${1}_*_r${2}_*/summary.json; do
    if [ -f "$f" ]; then echo "== skip $1 r$2"; return 0; fi
  done
  sh scripts/run.sh "$@" > /dev/null 2>&1 || echo "== run $1 r$2 exited with an error"
)
export CACHE=1 POW=1 POW_AHEAD=1 KNOWN_VISITS=3 GRAD_EVERY=10 FQ_ORDER=fifo
for rep in $(seq 1 ${REPS:-3}); do
  CRAWLER=rotating MINT=1 WALK=1 run S90_walk $rep
  CRAWLER=cookie-farm STICKY=1 run S90_farm $rep
done
echo "FIFO RUNS DONE"
