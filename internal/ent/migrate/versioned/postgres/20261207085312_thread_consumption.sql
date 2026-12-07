-- Modify "threads" table
ALTER TABLE "threads" ADD COLUMN "user_turn_count" bigint NOT NULL DEFAULT 0, ADD COLUMN "total_tokens" bigint NOT NULL DEFAULT 0, ADD COLUMN "total_cost" double precision NOT NULL DEFAULT 0, ADD COLUMN "unpriced_call_count" bigint NOT NULL DEFAULT 0, ADD COLUMN "cost_per_turn" double precision NOT NULL DEFAULT 0, ADD COLUMN "tokens_per_turn" double precision NOT NULL DEFAULT 0, ADD COLUMN "last_usage_at" timestamptz NULL, ADD COLUMN "high_consumption" character varying NOT NULL DEFAULT 'none', ADD COLUMN "usage_refreshed_at" timestamptz NULL;
-- Create index "threads_by_project_id_high_consumption" to table: "threads"
CREATE INDEX "threads_by_project_id_high_consumption" ON "threads" ("project_id", "high_consumption");
-- Create index "threads_by_project_id_last_usage_at" to table: "threads"
CREATE INDEX "threads_by_project_id_last_usage_at" ON "threads" ("project_id", "last_usage_at");
