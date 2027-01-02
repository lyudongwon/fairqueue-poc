#!/bin/sh
# Stage 26 (asked for by the user): S91 = S77_walk with a slower solver. Each challenge takes the crawler
# 0.25-0.5 s (CRAWLER_SOLVE=native), 4 at a time, instead of milliseconds without limit. 3 reps.
set -eu
cd "$(dirname "$0")/.."
. scripts/lanes.env
run() (
  for f in results/runs/${1}_*_r${2}_*/summary.json; do
    if [ -f "$f" ]; then echo "== skip $1 r$2"; return 0; fi
  done
  sh scripts/run.sh "$@" > /dev/null 2>&1 || echo "== run $1 r$2 exited with an error"
)
export CACHE=1 POW=1 POW_AHEAD=1 KNOWN_VISITS=3 GRAD_EVERY=10 CRAWLER_SOLVE=native
for rep in $(seq 1 ${REPS:-3}); do
  CRAWLER=rotating MINT=1 WALK=1 run S91_walk $rep
done
echo "NATIVE RUNS DONE"
