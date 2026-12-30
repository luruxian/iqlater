-- Modify "threads" table
ALTER TABLE "threads" ADD COLUMN "title" character varying NOT NULL DEFAULT '', ADD COLUMN "title_source" character varying NOT NULL DEFAULT 'none', ADD COLUMN "title_checked_at" timestamptz NULL;
