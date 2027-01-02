-- Drop index "threads_by_thread_id" from table: "threads"
DROP INDEX "threads_by_thread_id";
-- Drop index "threads_thread_id_key" from table: "threads"
DROP INDEX "threads_thread_id_key";
-- Create index "threads_by_project_id_thread_id" to table: "threads"
CREATE UNIQUE INDEX "threads_by_project_id_thread_id" ON "threads" ("project_id", "thread_id");
-- Drop index "traces_by_trace_id" from table: "traces"
DROP INDEX "traces_by_trace_id";
-- Drop index "traces_trace_id_key" from table: "traces"
DROP INDEX "traces_trace_id_key";
-- Create index "traces_by_project_id_trace_id" to table: "traces"
CREATE UNIQUE INDEX "traces_by_project_id_trace_id" ON "traces" ("project_id", "trace_id");
