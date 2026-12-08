#!/usr/bin/env bash
# 职责: 为业务验收 E2E 准备测试库：初始化系统、创建第二个组织，并从开发库复制真实渠道和价格。
# 关联文件:
#   frontend/tests/business/helpers.ts
#   frontend/playwright.config.ts
#   internal/server/api/system.go
# 遵循的 Rules:
#   .agents/rules/e2e.md
# 注意事项:
#   只写入 E2E_DB（默认 iqlater_chat_test），开发库只读。
#   开发库的公司 1（平台公司）渠道映射到测试库平台公司，公司 2 映射到 e2e-org-B。
#   渠道凭证直接从开发库读出写入测试库，不落盘、不打印。
set -euo pipefail

API=${AXONHUB_API_URL:-http://localhost:8099}
E2E_DB=${E2E_DB:-postgres://localhost:5432/iqlater_chat_test?sslmode=disable}
REPO_ROOT=$(cd "$(dirname "$0")/../../.." && pwd)
DEV_DSN=${DEV_DSN:-$(grep -E '^\s*dsn:' "$REPO_ROOT/config.yml" | sed -E 's/.*dsn: *"([^"]+)".*/\1/')}
OWNER_EMAIL=${AXONHUB_ADMIN_EMAIL:-my@example.com}
OWNER_PASSWORD=${AXONHUB_ADMIN_PASSWORD:-pwd123456}
ORG_B=e2e-org-B

curl -s -X POST "$API/admin/system/initialize" -H 'Content-Type: application/json' \
  -d "{\"ownerEmail\":\"$OWNER_EMAIL\",\"ownerPassword\":\"$OWNER_PASSWORD\",\"ownerFirstName\":\"Admin\",\"ownerLastName\":\"User\",\"brandName\":\"AxonHub\"}" >/dev/null || true

TOKEN=$(curl -sf -X POST "$API/admin/auth/signin" -H 'Content-Type: application/json' \
  -d "{\"email\":\"$OWNER_EMAIL\",\"password\":\"$OWNER_PASSWORD\"}" | python3 -I -c 'import json,sys;print(json.load(sys.stdin)["token"])')

gql() {
  curl -sf -X POST "$API/admin/graphql" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d "$1"
}

PLATFORM_ID=$(psql "$E2E_DB" -Atc "select id from companies where is_platform limit 1")
ORG_B_ID=$(psql "$E2E_DB" -Atc "select id from companies where name='$ORG_B' limit 1")
if [ -z "$ORG_B_ID" ]; then
  gql "{\"query\":\"mutation { createCompany(name: \\\"$ORG_B\\\") { id } }\"}" >/dev/null
  ORG_B_ID=$(psql "$E2E_DB" -Atc "select id from companies where name='$ORG_B' limit 1")
fi

if [ "$(psql "$E2E_DB" -Atc 'select count(*) from channels')" = "0" ]; then
  pg_dump "$DEV_DSN" --data-only --column-inserts \
    -t channels -t channel_model_prices -t channel_model_price_versions \
    | grep -vE '^(SET|SELECT pg_catalog)' | psql -q "$E2E_DB" >/dev/null
  DEV_PLATFORM_ID=$(psql "$DEV_DSN" -Atc "select id from companies where is_platform limit 1")
  psql -q "$E2E_DB" >/dev/null <<SQL
update channels set company_id = case when company_id = $DEV_PLATFORM_ID then $PLATFORM_ID else $ORG_B_ID end;
select setval(pg_get_serial_sequence('channels','id'), (select max(id) from channels));
select setval(pg_get_serial_sequence('channel_model_prices','id'), (select max(id) from channel_model_prices));
select setval(pg_get_serial_sequence('channel_model_price_versions','id'), (select max(id) from channel_model_price_versions));
SQL
fi

psql "$E2E_DB" -Atc "select c.id, c.name, co.name, c.status from channels c join companies co on co.id=c.company_id where c.deleted_at=0 order by c.id"
