ALTER TABLE marketing_agent_claim_receipt MODIFY COLUMN status ENUM('pending','executed','stale','failed') NOT NULL;
