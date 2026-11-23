-- 回滚前须按原提案核对并保留失败回执。
ALTER TABLE cart_agent_remove_receipt MODIFY COLUMN status ENUM('executed','stale') NOT NULL;
