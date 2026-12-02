-- Create index "chat_attachments_by_message_part_index" to table: "chat_attachments"
CREATE INDEX "chat_attachments_by_message_part_index" ON "chat_attachments" ("message_id", "part_index");
-- Create index "chat_attachments_by_project_sha256" to table: "chat_attachments"
CREATE INDEX "chat_attachments_by_project_sha256" ON "chat_attachments" ("project_id", "sha256");
-- Create index "chat_classifications_by_llm_request_stage" to table: "chat_classifications"
CREATE INDEX "chat_classifications_by_llm_request_stage" ON "chat_classifications" ("llm_request_id", "stage");
-- Create index "chat_classifications_by_version_category" to table: "chat_classifications"
CREATE INDEX "chat_classifications_by_version_category" ON "chat_classifications" ("classifier_version", "category");
-- Create index "chat_conversations_by_project_user_api_key_end_user" to table: "chat_conversations"
CREATE INDEX "chat_conversations_by_project_user_api_key_end_user" ON "chat_conversations" ("project_id", "user_id", "api_key_id", "end_user_id");
-- Create index "chat_conversations_by_project_user_external_id" to table: "chat_conversations"
CREATE UNIQUE INDEX "chat_conversations_by_project_user_external_id" ON "chat_conversations" ("project_id", "user_id", "external_id", "deleted_at") WHERE (external_id IS NOT NULL);
-- Create index "chat_conversations_by_project_user_last_message_at" to table: "chat_conversations"
CREATE INDEX "chat_conversations_by_project_user_last_message_at" ON "chat_conversations" ("project_id", "user_id", "last_message_at");
-- Create index "chat_feedbacks_by_message_created_at" to table: "chat_feedbacks"
CREATE INDEX "chat_feedbacks_by_message_created_at" ON "chat_feedbacks" ("message_id", "created_at");
-- Create index "chat_feedbacks_by_project_created_at" to table: "chat_feedbacks"
CREATE INDEX "chat_feedbacks_by_project_created_at" ON "chat_feedbacks" ("project_id", "created_at");
-- Create index "chat_llm_attempts_by_llm_request_id" to table: "chat_llm_attempts"
CREATE INDEX "chat_llm_attempts_by_llm_request_id" ON "chat_llm_attempts" ("llm_request_id");
-- Create index "chat_llm_requests_by_conversation_id" to table: "chat_llm_requests"
CREATE INDEX "chat_llm_requests_by_conversation_id" ON "chat_llm_requests" ("conversation_id");
-- Create index "chat_llm_requests_by_project_started_at" to table: "chat_llm_requests"
CREATE INDEX "chat_llm_requests_by_project_started_at" ON "chat_llm_requests" ("project_id", "started_at");
-- Create index "chat_llm_requests_by_request_id" to table: "chat_llm_requests"
CREATE INDEX "chat_llm_requests_by_request_id" ON "chat_llm_requests" ("request_id");
-- Create index "chat_messages_by_conversation_prefix_hash" to table: "chat_messages"
CREATE UNIQUE INDEX "chat_messages_by_conversation_prefix_hash" ON "chat_messages" ("conversation_id", "prefix_hash", "deleted_at") WHERE ((role)::text <> 'assistant'::text);
-- Create index "chat_messages_by_conversation_sequence" to table: "chat_messages"
CREATE INDEX "chat_messages_by_conversation_sequence" ON "chat_messages" ("conversation_id", "sequence");
-- Create index "chat_messages_by_parent_message_id" to table: "chat_messages"
CREATE INDEX "chat_messages_by_parent_message_id" ON "chat_messages" ("parent_message_id");
-- Create index "chat_messages_by_project_prefix_hash" to table: "chat_messages"
CREATE INDEX "chat_messages_by_project_prefix_hash" ON "chat_messages" ("project_id", "prefix_hash") WHERE ((role)::text <> 'assistant'::text);
