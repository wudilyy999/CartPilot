create table if not exists write_guard (id int primary key) engine=InnoDB;
insert ignore into write_guard (id) values (1);
create table if not exists records (
  kind varchar(50) not null, owner varchar(120) not null, id varchar(160) not null, payload longtext not null,
  primary key(kind,owner,id), index records_id(kind,id)
) engine=InnoDB default charset=utf8mb4 collate=utf8mb4_bin;
create table if not exists inventory (
  sku varchar(100) primary key, price int not null check(price>=0), stock int not null check(stock>=0)
) engine=InnoDB default charset=utf8mb4 collate=utf8mb4_bin;

create table if not exists image_assets (id varchar(64) primary key, owner varchar(120) not null, kind varchar(20) not null, media_type varchar(32) not null, content mediumblob not null) engine=InnoDB default charset=utf8mb4 collate=utf8mb4_bin;

create table if not exists order_outbox (
  event_id varchar(64) primary key, buyer_id varchar(120) not null, order_no varchar(160) not null,
  delivery_state varchar(20) not null, attempts int not null, created_ms bigint not null,
  due_ms bigint not null, first_failure_ms bigint, finished_ms bigint, letter_id varchar(64),
  index outbox_due(delivery_state,due_ms),
  index outbox_order(order_no,delivery_state)
) engine=InnoDB default charset=utf8mb4 collate=utf8mb4_bin;
create table if not exists order_search (
  order_no varchar(160) primary key, buyer_id varchar(120) not null, shop_id varchar(120) not null,
  created_ms bigint not null, created_subms int, summary_json longtext not null,
  index search_shop_time(shop_id,created_ms,order_no),
  index search_buyer_time(buyer_id,created_ms,order_no),
  index search_created(created_ms,order_no)
) engine=InnoDB default charset=utf8mb4 collate=utf8mb4_bin;

create table if not exists commerce_deadline (
  task_kind varchar(12) not null, buyer_id varchar(120) not null, ref_no varchar(160) not null,
  due_ms bigint not null, primary key(task_kind,buyer_id,ref_no), index commerce_due(due_ms)
) engine=InnoDB default charset=utf8mb4 collate=utf8mb4_bin;

create table if not exists logistics_outbox (
  event_key varchar(160) primary key, buyer_id varchar(120) not null, order_no varchar(160) not null,
  delivery_state varchar(20) not null, attempts int not null, created_ms bigint not null,
  due_ms bigint not null, finished_ms bigint, message_id varchar(64), reason varchar(80),
  index logistics_due(delivery_state,due_ms)
) engine=InnoDB default charset=utf8mb4 collate=utf8mb4_bin;
