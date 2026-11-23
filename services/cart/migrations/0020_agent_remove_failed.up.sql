ALTER TABLE cart_agent_remove_receipt MODIFY COLUMN status ENUM('executed','stale','failed') NOT NULL;
