-- Modify "projects" table
ALTER TABLE "projects" ADD COLUMN "monthly_budget" double precision NULL, ADD COLUMN "budget_warn_percent" bigint NULL, ADD COLUMN "spend_suspended_at" timestamptz NULL;
