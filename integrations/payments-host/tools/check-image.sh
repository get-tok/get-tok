#!/usr/bin/env bash
set -euo pipefail

# Qualify the actual runtime image with disposable PostgreSQL, the deployment's
# separate database roles and no external provider access or real credentials.
if [[ $# -ne 1 ]]; then
  echo 'Usage: check-image.sh LOCAL_IMAGE' >&2
  exit 2
fi
image=$1
fixture=$(mktemp -d "${TMPDIR:-/tmp}/gettok-image-XXXXXXXX")
network="${fixture##*/}"
database="$network-db"
migration="$network-migrate"
host="$network-host"

cleanup() {
  local status=$?
  trap - EXIT
  if (( status != 0 )); then
    docker logs "$host" >&2 || true
    docker logs "$database" >&2 || true
  fi
  local name
  for name in "$host" "$migration" "$database"; do
    if docker container inspect "$name" >/dev/null 2>&1; then
      docker rm --force --volumes "$name" >/dev/null || status=1
    fi
  done
  if docker network inspect "$network" >/dev/null 2>&1; then
    docker network rm "$network" >/dev/null || status=1
  fi
  rm -rf -- "$fixture" || status=1
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# The database image matches the pinned production compose. The internal
# network has no external route, so even an unexpected provider call fails.
docker network create --internal "$network" >/dev/null
docker run --detach --name "$database" --network "$network" \
  -e POSTGRES_PASSWORD=ci-postgres-only -e POSTGRES_DB=payments \
  postgres@sha256:e742a2668255221388004f3a42b6150a2103f5054ab3a4a93ae9e4f01e551c35 >/dev/null
for (( attempt=0; attempt<60; attempt++ )); do
  if docker exec "$database" pg_isready -h 127.0.0.1 -U postgres -d payments >/dev/null; then
    break
  fi
  sleep 1
done
docker exec "$database" pg_isready -h 127.0.0.1 -U postgres -d payments

docker exec -i "$database" psql -X -q -1 -U postgres -d payments -v ON_ERROR_STOP=1 <<'SQL'
CREATE ROLE payment_owner LOGIN PASSWORD 'ci-owner-only';
CREATE ROLE payment_app LOGIN PASSWORD 'ci-app-only';
GRANT CREATE ON DATABASE payments TO payment_owner;
SQL
cat > "$fixture/config.json" <<'JSON'
{
  "scope": {"applicationId":"gettok","provider":"paddle","paymentAccountId":"image-ci","environment":"sandbox"},
  "producerNamespace":"image-ci-producer","consumerId":"image-ci-consumer",
  "paymentSchema":"ci_payments","jobSchema":"ci_jobs",
  "callbackUrl":"http://127.0.0.1:18080/internal/payments/evidence",
  "webhookEndpointId":"image-ci-endpoint","hostname":"127.0.0.1","port":8787,
  "offers":[{"applicationId":"gettok","offerId":"monthly-v1","version":"1","policyVersion":"p1","profile":"monthly","currency":"USD","allowZeroTotal":false,"lines":[{"providerPriceRef":"pri_fixture","benefitSlotId":"allowance","quantity":1}]}]
}
JSON
chmod 644 "$fixture/config.json"
mount_config=(--mount "type=bind,source=$fixture/config.json,target=/config.json,readonly")

# Run the shipped migration entrypoint as the schema owner, without provider
# credentials. Apply the same runtime grants documented by the deploy owner.
timeout 90s docker run --rm --name "$migration" --network "$network" \
  "${mount_config[@]}" -e GETTOK_PAYMENTS_CONFIG=/config.json \
  -e "GETTOK_PAYMENTS_MIGRATION_DATABASE_URL=postgresql://payment_owner:ci-owner-only@$database:5432/payments?sslmode=disable" \
  "$image" migrate
docker exec -i "$database" psql -X -q -1 -U postgres -d payments -v ON_ERROR_STOP=1 <<'SQL'
SET ROLE payment_owner;
GRANT USAGE ON SCHEMA ci_payments, ci_jobs TO payment_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA ci_payments, ci_jobs TO payment_app;
REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA ci_jobs FROM PUBLIC;
GRANT EXECUTE ON FUNCTION ci_jobs.job_now(), ci_jobs.create_queue(text, jsonb) TO payment_app;
SQL

docker run --detach --name "$host" --network "$network" \
  "${mount_config[@]}" -e GETTOK_PAYMENTS_CONFIG=/config.json \
  -e GETTOK_PAYMENTS_ENABLE=true \
  -e "GETTOK_PAYMENTS_DATABASE_URL=postgresql://payment_app:ci-app-only@$database:5432/payments?sslmode=disable" \
  -e GETTOK_PAYMENTS_SERVICE_SECRET=synthetic-image-ci-service-secret-0000000000 \
  -e GETTOK_PAYMENTS_CALLBACK_SECRET=synthetic-image-ci-callback-secret-0000000000 \
  -e GETTOK_PAYMENTS_PADDLE_API_KEY=synthetic-never-valid-key \
  -e GETTOK_PAYMENTS_WEBHOOK_SECRET=synthetic-image-ci-webhook-secret-0000000000 \
  "$image" >/dev/null

# Probe only from the host's own loopback. A scoped read of absent custody
# must reach PostgreSQL and return a typed refusal, not a startup error.
check_runtime() {
  docker exec -i "$host" node --input-type=module <<'JS'
import assert from 'node:assert/strict';
import { setTimeout as delay } from 'node:timers/promises';
const base = 'http://127.0.0.1:8787';
const deadline = Date.now() + 60_000;
let ready;
while (Date.now() < deadline) {
  try {
    ready = await fetch(base, { signal: AbortSignal.timeout(1000) });
    break;
  } catch {
    await delay(1000);
  }
}
assert.equal(ready?.status, 405, 'configured listener must become ready');
assert.equal(ready.headers.get('x-payments-contract'), '1');
const request = { method: 'POST', headers: { 'content-type': 'application/json' },
  body: JSON.stringify({ buyerId: 'image-ci-buyer', intentId: 'image-ci-absent' }),
  signal: AbortSignal.timeout(10_000) };
const denied = await fetch(base + '/v1/purchases/read', request);
assert.equal(denied.status, 401);
const result = await fetch(base + '/v1/purchases/read', { ...request, headers: {
  ...request.headers, authorization: 'Bearer ' + process.env.GETTOK_PAYMENTS_SERVICE_SECRET,
  'x-payments-contract': '1', 'x-payments-application': 'gettok',
  'x-payments-account': 'image-ci', 'x-payments-environment': 'sandbox',
}, signal: AbortSignal.timeout(10_000) });
assert.equal(result.status, 200);
assert.deepEqual(await result.json(), { kind: 'rejected', code: 'ownership_mismatch' });
JS
}

# Stop must drain the actual Node entrypoint and workers. Restart the same
# container against the retained database and verify the same read boundary.
check_runtime
docker stop --time 30 "$host" >/dev/null
test "$(docker container inspect --format '{{.State.ExitCode}}' "$host")" = 0
docker start "$host" >/dev/null
check_runtime
docker stop --time 30 "$host" >/dev/null
test "$(docker container inspect --format '{{.State.ExitCode}}' "$host")" = 0
