"""用内存 SQL 执行压测工具的同一条对账查询。"""
from pathlib import Path
import sqlite3
import unittest


class SoakAuditTest(unittest.TestCase):
    def test_run_scope_order_line_and_release_identifiers(self):
        db = sqlite3.connect(":memory:")
        self.addCleanup(db.close)
        db.executescript("""
            ATTACH ':memory:' AS order_db_0;
            ATTACH ':memory:' AS inventory_db;
            CREATE TABLE order_db_0.trade_00(trade_no, status, buyer_id, idempotency_key);
            CREATE TABLE order_db_0.shop_order_00(order_no, trade_no);
            CREATE TABLE order_db_0.order_item_00(order_no, sku_id, quantity);
            CREATE TABLE inventory_db.stock_reservation(trade_no, sku_id, quantity, status);
            CREATE TABLE inventory_db.stock_ledger(biz_no, sku_id, biz_type, delta_available, delta_reserved, delta_sold);
            INSERT INTO order_db_0.trade_00 VALUES ('T-real','closed',100,'B123-0-1'),
              ('T-previous','closed',100,'B1230-0-1'), ('T-other-buyer','closed',99,'B123-1-1');
            INSERT INTO order_db_0.shop_order_00 VALUES ('O1','T-real'),('O2','T-real');
            INSERT INTO order_db_0.order_item_00 VALUES ('O1',7,1),('O2',7,2),('O1',8,1),('O1',9,2),('O1',13,1);
            INSERT INTO inventory_db.stock_reservation VALUES ('T-real',7,3,3),('T-real',9,2,1),
              ('T-real',10,1,3),('B123-0-1',8,1,3),('T-real',13,1,3);
            INSERT INTO inventory_db.stock_ledger VALUES ('T-real',7,'release',3,-3,0),
              ('T-real',7,'reserve',-3,3,0), ('O1',9,'release',2,-2,0), ('T-real',9,'reserve',-2,2,0),
              ('T-real',11,'release',1,-1,0), ('T-real',12,'reserve',-1,1,0), ('T-real',13,'release',1,-1,0);
        """)
        query = Path(__file__).with_name("soak_audit.sql").read_text().replace("{shard}", "00")
        self.assertEqual(db.execute(query, (100, 110, "B123-%")).fetchall(), [
            ("T-real", "closed", 7, 3, 3, 3, -3, 3, 0, 3, -3, 0),
            ("T-real", "closed", 8, 1, 0, 0, 0, 0, 0, 0, 0, 0),
            ("T-real", "closed", 9, 2, 2, 1, -2, 2, 0, 0, 0, 0),
            ("T-real", "closed", 10, 0, 1, 3, 0, 0, 0, 0, 0, 0),
            ("T-real", "closed", 11, 0, 0, 0, 0, 0, 0, 1, -1, 0),
            ("T-real", "closed", 12, 0, 0, 0, -1, 1, 0, 0, 0, 0),
            ("T-real", "closed", 13, 1, 1, 3, 0, 0, 0, 1, -1, 0),
        ])
