ALTER TABLE agent_run ADD KEY idx_metrics_created (created_at);
ALTER TABLE agent_tool_call ADD KEY idx_metrics_created (created_at, tool, latency_ms);
ALTER TABLE agent_proposal ADD KEY idx_metrics_created (created_at), ADD KEY idx_metrics_decided (decided_at, decision);
ALTER TABLE automation_trigger ADD KEY idx_metrics_created (created_at, outcome);
