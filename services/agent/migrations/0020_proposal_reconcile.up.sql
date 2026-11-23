ALTER TABLE agent_proposal
  ADD COLUMN reconcile_checked_at DATETIME(6) NULL,
  ADD INDEX idx_proposal_reconcile (status,reconcile_checked_at,id);
