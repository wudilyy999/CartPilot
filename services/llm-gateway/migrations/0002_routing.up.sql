ALTER TABLE llm_call
  ADD COLUMN scene VARCHAR(32) NOT NULL DEFAULT '' AFTER subject,
  ADD COLUMN provider VARCHAR(64) NOT NULL DEFAULT '' AFTER scene,
  ADD COLUMN attempts INT NOT NULL DEFAULT 0 AFTER status,
  ADD INDEX idx_scene_time(scene, created_at);
