ALTER TABLE agent_proposal ADD COLUMN buyer_decision_session VARCHAR(64) NOT NULL DEFAULT '' AFTER decision;
