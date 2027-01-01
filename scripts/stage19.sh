#!/bin/sh
# Stage 19 (EXPERIMENT_PLAN.md, step 3): one feature at a time on top of scripts/lanes.env, 3 reps, interleaved.
#   S52 = S35/S36/S37 again with the same code, interleaved: the reference for everything here
#   S40 CACHE   S41 RESERVE_LIGHT   S42 POW, crawler waits   S43 POW, crawler solves
#   S44 KNOWN_VISITS (farm)   S49 same, regulars not registered   S50/S51 the same pair with GRAD_EVERY=10
#   S45/S46 HUMAN_POP 0 and 80 without/with cache (walk)   S47/S48 light-only walk crawler without/with reserve
set -eu
cd "$(dirname "$0")/.."
. scripts/lanes.env
run() (
  for f in results/runs/${1}_*_r${2}_*/summary.json; do
    if [ -f "$f" ]; then echo "== skip $1 r$2"; return 0; fi
  done
  sh scripts/run.sh "$@" > /dev/null 2>&1 || echo "== run $1 r$2 exited with an error"
)
all() { # id rep: the three crawlers
  CRAWLER=rotating MINT=1 run ${1}_mint $2
  CRAWLER=rotating MINT=1 WALK=1 run ${1}_walk $2
  CRAWLER=cookie-farm STICKY=1 run ${1}_farm $2
}
for rep in $(seq 1 ${REPS:-3}); do
  all S52 $rep
  if [ $rep = 3 ]; then
    MODE=none BOUNCE= CRAWLER=none C=0 run S33 3
    CRAWLER=none C=0 run S34 3
  fi
  (export CACHE=1; all S40 $rep)
  (export RESERVE_LIGHT=1; all S41 $rep)
  (export POW=1; all S42 $rep)
  (export POW=1 CRAWLER_SOLVE=1; all S43 $rep)
  (export KNOWN_VISITS=3 CRAWLER=cookie-farm STICKY=1; run S44_farm $rep; HUMAN_REGISTER=0 run S49_farm $rep
   export GRAD_EVERY=10; run S50_farm $rep; HUMAN_REGISTER=0 run S51_farm $rep)
  (export CRAWLER=rotating MINT=1 WALK=1
   for p in 0 80; do HUMAN_POP=$p run S45_p$p $rep; HUMAN_POP=$p CACHE=1 run S46_p$p $rep; done
   [ $rep = 3 ] && exit 0
   export LIGHT=1; run S47_light $rep; RESERVE_LIGHT=1 run S48_light $rep)
done
