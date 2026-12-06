-- 回答の生成を OpenAI から Claude に切り替えたため、使用量のテーブルを AI の種類によらない名前にする。
-- OpenAI で記録した行はそのまま残る（model 列で見分けられる）。
RENAME TABLE openai_usage_logs TO ai_usage_logs;
ALTER TABLE ai_usage_logs
    RENAME INDEX openai_usage_logs_requested_at_index TO ai_usage_logs_requested_at_index,
    RENAME INDEX openai_usage_logs_model_index TO ai_usage_logs_model_index;
