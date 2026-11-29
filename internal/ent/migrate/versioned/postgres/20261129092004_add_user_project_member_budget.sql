-- Modify "user_projects" table
ALTER TABLE "user_projects" ADD COLUMN "monthly_budget" double precision NULL, ADD COLUMN "member_status" character varying NOT NULL DEFAULT 'active', ADD COLUMN "suspended_at" timestamptz NULL;
