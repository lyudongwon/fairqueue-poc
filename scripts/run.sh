#!/bin/sh
# One measured run. Usage: scripts/run.sh <SCENARIO> <REP>
# Env: MODE (gateway mode), CRAWLER (none|naive|rotating|...), C, WARMUP, DURATION, RATE
set -eu
SCEN=${1:?scenario id}
REP=${2:-1}
export MODE=${MODE:-none} CRAWLER=${CRAWLER:-none} C=${C:-0}
export RATE_PER_IP=${RATE_PER_IP:-2} BURST_PER_IP=${BURST_PER_IP:-2} GLOBAL_N=${GLOBAL_N:-4} ANON_N=${ANON_N:-2} COOKIE_M=${COOKIE_M:-4}
export FQ_ORDER=${FQ_ORDER:-} FQ_SLOTS=${FQ_SLOTS:-4} PROBATION_S=${PROBATION_S:-600} HUMAN_COOKIE_AGE_S=${HUMAN_COOKIE_AGE_S:-86400}
export ANON_SPLIT=${ANON_SPLIT:-} HUMAN_COOKIELESS=${HUMAN_COOKIELESS:-} ANON_ORDER=${ANON_ORDER:-} ANON_HEAVY_CAP=${ANON_HEAVY_CAP:-0}
export BOUNCE_ADAPTIVE=${BOUNCE_ADAPTIVE:-0} NEW_ORDER=${NEW_ORDER:-} IP_SPLIT=${IP_SPLIT:-} CRAWLER_IPS=${CRAWLER_IPS:-0} NEW_SPLIT=${NEW_SPLIT:-} BOUNCE=${BOUNCE:-} HUMAN_FIRSTVISIT=${HUMAN_FIRSTVISIT:-}
export GRAD_PAGES=${GRAD_PAGES:-0} TIERS=${TIERS:-} WALK=${WALK:-} IP_BIND=${IP_BIND:-} MINT=${MINT:-} STICKY=${STICKY:-} LIGHT=${LIGHT:-} FARM_SIZE=${FARM_SIZE:-100}
case "$MODE" in fq-*) export REGISTER_URL=http://gateway:9090/seen; [ "${HUMAN_REGISTER:-1}" = 1 ] || export REGISTER_URL= ;; *) export REGISTER_URL= ;; esac
export HUMAN_KNOWN=${HUMAN_KNOWN:-0} HUMAN_KEEP=${HUMAN_KEEP:-1} HUMAN_POP=${HUMAN_POP:-} MIXED=${MIXED:-mint,walk,cookie-farm} SHIFT=${SHIFT:-mint@0,cookie-farm@90,walk@150}
export CACHE=${CACHE:-} CACHE_TTL_S=${CACHE_TTL_S:-300} RESERVE_LIGHT=${RESERVE_LIGHT:-0} POW=${POW:-} POW_BACKLOG=${POW_BACKLOG:-8} POW_AHEAD=${POW_AHEAD:-} FIXED_CONFIG=${FIXED_CONFIG:-} CONTROLLER=${CONTROLLER:-}
CONTROLLER_URL=; [ -z "$CONTROLLER" ] || CONTROLLER_URL=http://controller:9100/decide; export CONTROLLER_URL
export KNOWN_VISITS=${KNOWN_VISITS:-0} KNOWN_BUDGET_MS=${KNOWN_BUDGET_MS:-2000} GRAD_EVERY=${GRAD_EVERY:-0}
export HUMAN_ENTRY=${HUMAN_ENTRY:-} HUMAN_SOLVE=${HUMAN_SOLVE:-1} CRAWLER_SOLVE=${CRAWLER_SOLVE:-} CRAWLER_CORES=${CRAWLER_CORES:-4}
export WARMUP=${WARMUP:-30} DURATION=${DURATION:-180} RATE=${RATE:-3} SEED=$REP

# Never measure uncommitted code (results/ is output, so it is exempt).
if [ -n "$(git status --porcelain -- . ':!results')" ]; then
  echo "refusing to run: uncommitted changes outside results/" >&2
  git status --short -- . ':!results' >&2
  exit 1
fi

RUN_ID="${SCEN}_${MODE}_${CRAWLER}_c${C}_r${REP}_$(date +%Y%m%dT%H%M%S)"
export RUN_DIR="results/runs/$RUN_ID"
mkdir -p "$RUN_DIR/raw"
export MSYS_NO_PATHCONV=1
DC="docker compose --profile run"
LOADERS=human
[ "$CRAWLER" != none ] && LOADERS="human crawler"
started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
echo "== $RUN_ID"

$DC rm -sf human crawler monitor >/dev/null 2>&1 || true
docker compose restart gitea >/dev/null
[ -z "$CONTROLLER" ] || $DC up -d --build --force-recreate controller >/dev/null
docker compose up -d --build --force-recreate gateway >/dev/null   # --build: never measure a stale gateway image (stage 8 lesson)
docker compose --profile tools run --rm tools sh -c \
  'until curl -sf -o /dev/null http://gateway:8080/api/healthz; do sleep 1; done'

$DC create $LOADERS >/dev/null
TARGETS="gitea=$(docker compose ps -q gitea) gateway=$(docker compose ps -q gateway)"
for s in $LOADERS; do TARGETS="$TARGETS $s=$($DC ps -aq $s)"; done
export TARGETS
$DC up -d monitor >/dev/null
sleep 2
$DC start $LOADERS >/dev/null
status=ok
for s in $LOADERS; do
  [ "$(docker wait "$($DC ps -aq $s)")" = 0 ] || status=failed
  $DC logs --no-log-prefix $s > "$RUN_DIR/raw/$s.log" 2>&1 || true
done

$DC stop monitor >/dev/null
[ -z "$CONTROLLER" ] || $DC rm -sf controller >/dev/null 2>&1
docker compose stop gateway >/dev/null   # SIGTERM -> flush gateway log
ended=$(date -u +%Y-%m-%dT%H:%M:%SZ)

cat > "$RUN_DIR/meta.json" <<EOF
{"run_id": "$RUN_ID", "scenario": "$SCEN", "rep": $REP, "mode": "$MODE", "crawler": "$CRAWLER",
 "c": $C, "gateway_params": {"rate_per_ip": $RATE_PER_IP, "burst_per_ip": $BURST_PER_IP, "global_n": $GLOBAL_N, "anon_n": $ANON_N, "cookie_m": $COOKIE_M, "fq_slots": $FQ_SLOTS, "fq_order": "$FQ_ORDER", "probation_s": $PROBATION_S, "human_cookie_age_s": $HUMAN_COOKIE_AGE_S, "anon_split": "$ANON_SPLIT", "anon_order": "$ANON_ORDER", "anon_heavy_cap": $ANON_HEAVY_CAP, "human_cookieless": "$HUMAN_COOKIELESS", "bounce": "$BOUNCE", "new_split": "$NEW_SPLIT", "new_order": "$NEW_ORDER", "bounce_adaptive": "$BOUNCE_ADAPTIVE", "ip_split": "$IP_SPLIT", "crawler_ips": "$CRAWLER_IPS", "human_firstvisit": "$HUMAN_FIRSTVISIT", "ip_bind": "$IP_BIND", "grad_pages": "$GRAD_PAGES", "tiers": "$TIERS", "walk": "$WALK", "mint": "$MINT", "sticky": "$STICKY", "light": "$LIGHT", "farm_size": "$FARM_SIZE", "human_known": "$HUMAN_KNOWN", "human_keep": "$HUMAN_KEEP", "human_pop": "$HUMAN_POP", "mixed": "$MIXED", "shift": "$SHIFT", "cache": "$CACHE", "cache_ttl_s": "$CACHE_TTL_S", "reserve_light": "$RESERVE_LIGHT", "pow": "$POW", "pow_backlog": "$POW_BACKLOG", "pow_ahead": "$POW_AHEAD", "fixed_config": "$FIXED_CONFIG", "controller": "$CONTROLLER", "known_visits": "$KNOWN_VISITS", "known_budget_ms": "$KNOWN_BUDGET_MS", "grad_every": "$GRAD_EVERY", "human_solve": "$HUMAN_SOLVE", "human_entry": "$HUMAN_ENTRY", "human_register": "${HUMAN_REGISTER:-1}", "crawler_solve": "$CRAWLER_SOLVE", "crawler_cores": "$CRAWLER_CORES"},
 "warmup_s": $WARMUP, "duration_s": $DURATION, "human_rate": $RATE, "seed": $SEED,
 "git": "$(git rev-parse --short HEAD)",
 "started": "$started", "ended": "$ended", "status": "$status"}
EOF
docker compose --profile tools run --rm tools python analysis/summarize.py "$RUN_DIR" > /dev/null
echo "== $RUN_ID $status"
