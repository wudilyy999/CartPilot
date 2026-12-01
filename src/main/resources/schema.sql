create table if not exists write_guard (id int primary key);
merge into write_guard key(id) values (1);
create table if not exists records (kind varchar(50), owner varchar(120), id varchar(160), payload clob not null, primary key(kind,owner,id));
create table if not exists inventory (sku varchar(100) primary key, price int not null check(price>=0), stock int not null check(stock>=0));

create table if not exists image_assets (id varchar(64) primary key, owner varchar(120) not null, kind varchar(20) not null, media_type varchar(32) not null, content blob not null);
