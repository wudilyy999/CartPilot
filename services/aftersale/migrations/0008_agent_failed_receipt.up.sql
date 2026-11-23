ALTER TABLE aftersale_agent_receipt MODIFY COLUMN status ENUM('executed','stale','failed') NOT NULL;
