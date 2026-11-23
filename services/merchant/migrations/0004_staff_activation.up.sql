-- 被邀请员工的一次性激活码（docs/platform/05 M-SHOP-05..06）：邀请未设置密码的账号时生成，明文只在邀请响应中出现一次，
-- 库里只存内容指纹；72 小时有效，员工用它设置密码后清空。再次邀请未激活账号会生成新码，旧码随之作废。
ALTER TABLE merchant_account
  ADD COLUMN activation_digest VARCHAR(64) NULL,
  ADD COLUMN activation_expires_at DATETIME(3) NULL;
