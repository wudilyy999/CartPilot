CREATE TABLE product_presence_epoch (
  id TINYINT PRIMARY KEY,
  stamp BINARY(16) NOT NULL
);
INSERT INTO product_presence_epoch VALUES (1, UUID_TO_BIN(UUID()));
CREATE TRIGGER product_presence_created AFTER INSERT ON spu FOR EACH ROW
  UPDATE product_presence_epoch SET stamp=UUID_TO_BIN(UUID()) WHERE id=1;
CREATE TRIGGER product_presence_renumbered AFTER UPDATE ON spu FOR EACH ROW
BEGIN
  IF OLD.id<>NEW.id THEN
    UPDATE product_presence_epoch SET stamp=UUID_TO_BIN(UUID()) WHERE id=1;
  END IF;
END;
