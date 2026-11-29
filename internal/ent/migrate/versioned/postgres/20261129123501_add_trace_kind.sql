-- Modify "traces" table
ALTER TABLE "traces" ADD COLUMN "kind" character varying NOT NULL DEFAULT 'user';
