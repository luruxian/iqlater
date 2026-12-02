-- Modify "chat_llm_requests" table
ALTER TABLE "chat_llm_requests" ALTER COLUMN "input_message_id" DROP NOT NULL;
