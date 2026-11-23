-- logistics_db：运单与轨迹（docs/platform/09 §9）。
CREATE TABLE shipment (
  id BIGINT PRIMARY KEY,
  waybill_no VARCHAR(64) NOT NULL,
  carrier VARCHAR(32) NOT NULL,
  order_no VARCHAR(32) NOT NULL,
  status VARCHAR(16) NOT NULL DEFAULT 'created',
  delivered_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_carrier_waybill (carrier, waybill_no),
  UNIQUE KEY uk_order (order_no)
);
CREATE TABLE tracking_event (
  id BIGINT PRIMARY KEY,
  waybill_no VARCHAR(64) NOT NULL,
  event_time DATETIME(3) NOT NULL,
  event_code VARCHAR(32) NOT NULL,
  description VARCHAR(500) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_waybill_time_code (waybill_no, event_time, event_code),
  KEY idx_waybill_time (waybill_no, event_time)
);
