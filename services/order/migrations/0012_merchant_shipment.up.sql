-- 与分片订单在同一物理库存运单。当前单库部署保证承运商运单号唯一。
CREATE TABLE merchant_shipment (
  order_no VARCHAR(32) NOT NULL PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  carrier VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  waybill_no VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_carrier_waybill (carrier, waybill_no)
);
