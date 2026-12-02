-- Create index "chat_messages_by_project_id_content_hash" to table: "chat_messages"
CREATE INDEX "chat_messages_by_project_id_content_hash" ON "chat_messages" ("project_id", "content_hash") WHERE ((role)::text <> 'assistant'::text);
