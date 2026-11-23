ALTER TABLE automation_trigger DROP KEY idx_metrics_created;
ALTER TABLE agent_proposal DROP KEY idx_metrics_created, DROP KEY idx_metrics_decided;
ALTER TABLE agent_tool_call DROP KEY idx_metrics_created;
ALTER TABLE agent_run DROP KEY idx_metrics_created;
