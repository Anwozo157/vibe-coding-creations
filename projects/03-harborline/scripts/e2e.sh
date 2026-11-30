#!/usr/bin/env bash
# End-to-end check: the Python model and the Go engine together, all three
# demo stories, then the model switched off to prove Sentinel falls back.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$(mktemp -d)"
SPORT="${SCORER_PORT:-18000}" GPORT="${SENTINEL_PORT:-18080}"
cleanup() { kill "${SC_PID:-}" "${SE_PID:-}" 2>/dev/null || true; [ -n "${KEEP:-}" ] || rm -rf "$WORK"; }
trap cleanup EXIT

(cd "$ROOT/services/scorer" && SCORER_ADDR=127.0.0.1:$SPORT exec python3 -m harborline_scorer.server >"$WORK/scorer.log" 2>&1) & SC_PID=$!
(cd "$ROOT/services/sentinel" && go build -o "$WORK/sentinel" ./cmd/sentinel)
ADDR=:$GPORT SCORER_URL=http://127.0.0.1:$SPORT "$WORK/sentinel" >"$WORK/sentinel.log" 2>&1 & SE_PID=$!
for _ in $(seq 60); do curl -sf "localhost:$SPORT/healthz" >/dev/null && curl -sf "localhost:$GPORT/healthz" >/dev/null && break; sleep 0.5; done

play() { # story -> events file
  timeout 10 curl -sN "localhost:$GPORT/v1/users/e2e-$1/stream" >"$WORK/$1.sse" & local c=$!
  sleep 0.3
  curl -sf -XPOST "localhost:$GPORT/v1/demo/e2e-$1/reset" >/dev/null
  curl -sf -XPOST "localhost:$GPORT/v1/demo/e2e-$1/scenario/$1" >/dev/null
  sleep "$2"; kill $c 2>/dev/null || true
}
play takeover 4; play wallet 7; play scam 8

python3 - "$WORK" <<'PY'
import json, sys, pathlib
work = pathlib.Path(sys.argv[1]); ok = True
want = {"takeover": "alert", "wallet": "block", "scam": "hold"}
for story, kind in want.items():
    evs = [json.loads(l[6:]) for l in (work / f"{story}.sse").read_text().splitlines() if l.startswith("data: ")]
    hits = [e for e in evs if e["kind"] == kind and e.get("risk")]
    for e in hits:
        print(f"{story:9} {e['kind']:6} risk {e['risk']:.2f}  {e.get('model','?'):10}  {'; '.join(e.get('factors') or [])}")
    if not hits or any(e.get("model") != "hl-gbm-1.0" for e in hits):
        ok = False; print(f"FAIL: {story} did not produce a model-scored {kind}")
sys.exit(0 if ok else 1)
PY
curl -s "localhost:$GPORT/v1/audit/verify" | python3 -c "import json,sys;v=json.load(sys.stdin);print('ledger', 'verified' if v['ok'] else 'BROKEN', v['entries'], 'entries');sys.exit(0 if v['ok'] else 1)"
python3 - <<PY
import json,urllib.request
es=json.load(urllib.request.urlopen("http://localhost:$GPORT/v1/audit?limit=500"))["entries"]
models=sorted({e.get("model") for e in es if e.get("model")})
print("ledger models:", models)
assert "hl-gbm-1.0" in models
PY

kill $SC_PID; wait $SC_PID 2>/dev/null || true
play takeover 4
grep -q '"model":"heuristic-v1"' "$WORK/takeover.sse" && echo "fallback: model down, Sentinel answered with heuristic-v1" || { echo "FAIL: no fallback"; exit 1; }
grep -c "model scorer failed, using fallback" "$WORK/sentinel.log" | xargs echo "fallback warnings logged:"
echo "E2E PASSED"
