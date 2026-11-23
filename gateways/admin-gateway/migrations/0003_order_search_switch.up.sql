CREATE TABLE admin_order_search_switch (
 id TINYINT PRIMARY KEY,
 enabled BOOLEAN NOT NULL,
 updated_by VARCHAR(80) NOT NULL,
 updated_at DATETIME(3) NOT NULL
);
INSERT INTO admin_order_search_switch VALUES (1,TRUE,'系统默认',UTC_TIMESTAMP(3));
