-- 修改密码后，此前签发的所有 token 一律失效（按签发时间比较）。
ALTER TABLE users ADD COLUMN tokens_valid_after INTEGER NOT NULL DEFAULT 0;
