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
