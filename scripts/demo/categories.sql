-- 仅供独立的本地演示库初始化。现有记录保留，编号冲突则由数据库拒绝。
USE product_db;
START TRANSACTION;
INSERT INTO category(id,parent_id,level,name,path,sort)
SELECT 9100001,0,1,'数码','数码',1
WHERE NOT EXISTS (SELECT 1 FROM category WHERE parent_id=0 AND name='数码');
COMMIT;
