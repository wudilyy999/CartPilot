create table if not exists write_guard (id int primary key);
merge into write_guard key(id) values (1);
create table if not exists records (kind varchar(50), owner varchar(120), id varchar(160), payload clob not null, primary key(kind,owner,id));
create table if not exists inventory (sku varchar(100) primary key, price int not null check(price>=0), stock int not null check(stock>=0));

create table if not exists image_assets (id varchar(64) primary key, owner varchar(120) not null, kind varchar(20) not null, media_type varchar(32) not null, content blob not null);

create table if not exists order_outbox (
  event_id varchar(64) primary key, buyer_id varchar(120) not null, order_no varchar(160) not null,
  delivery_state varchar(20) not null, attempts int not null, created_ms bigint not null,
  due_ms bigint not null, first_failure_ms bigint, finished_ms bigint, letter_id varchar(64)
);
create table if not exists order_search (
  order_no varchar(160) primary key, buyer_id varchar(120) not null, shop_id varchar(120) not null,
  created_ms bigint not null, created_subms int, summary_json clob not null
);
create index if not exists outbox_due on order_outbox(delivery_state,due_ms);
create index if not exists outbox_order on order_outbox(order_no,delivery_state);
create index if not exists search_shop_time on order_search(shop_id,created_ms,order_no);
create index if not exists search_buyer_time on order_search(buyer_id,created_ms,order_no);
create index if not exists search_created on order_search(created_ms,order_no);

create table if not exists commerce_deadline (
  task_kind varchar(12) not null, buyer_id varchar(120) not null, ref_no varchar(160) not null,
  due_ms bigint not null, primary key(task_kind,buyer_id,ref_no)
);
create index if not exists commerce_due on commerce_deadline(due_ms);

create table if not exists logistics_outbox (
  event_key varchar(160) primary key, buyer_id varchar(120) not null, order_no varchar(160) not null,
  delivery_state varchar(20) not null, attempts int not null, created_ms bigint not null,
  due_ms bigint not null, finished_ms bigint, message_id varchar(64), reason varchar(80)
);
create index if not exists logistics_due on logistics_outbox(delivery_state,due_ms);
create index if not exists records_id on records(kind,id);
