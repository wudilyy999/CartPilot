-- 运营按事件 ID 查询、重放死信（A-OPS-02/03）。
ALTER TABLE mq_dead_letter ADD KEY idx_key (message_key);
