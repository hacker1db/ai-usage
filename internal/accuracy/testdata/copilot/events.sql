CREATE TABLE assistant_usage_events(session_id, event_id, model, created_at, input_tokens, cache_read_tokens, cache_write_tokens, output_tokens, reasoning_tokens, total_nano_aiu);
CREATE TABLE sessions(id,cwd,repository,branch,summary);
INSERT INTO assistant_usage_events VALUES ('one','a','test','2024-01-01T10:00:00Z',30,5,3,6,4,2500000000);
INSERT INTO assistant_usage_events SELECT * FROM assistant_usage_events;
