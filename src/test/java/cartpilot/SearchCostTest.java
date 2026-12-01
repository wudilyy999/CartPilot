package cartpilot;

import static org.junit.jupiter.api.Assertions.*;

import java.util.Map;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;

@SpringBootTest(
    properties =
        "spring.datasource.url=jdbc:h2:mem:searchcost;DATABASE_TO_LOWER=TRUE;QUERY_STATISTICS=TRUE")
class SearchCostTest {
  @Autowired Catalog catalog;
  @Autowired Backoffice office;
  @Autowired JdbcTemplate sql;

  long recordReads() {
    return sql.queryForObject(
        "select coalesce(sum(execution_count),0) from information_schema.query_statistics where"
            + " sql_statement like 'select payload from records%' or sql_statement like 'select"
            + " sku,price%from inventory%'",
        Long.class);
  }

  @Test
  void wholeCatalogSearchKeepsDatabaseReadsBounded() {
    catalog.search(Map.of());
    long before = recordReads(), started = System.nanoTime();
    var result = catalog.search(Map.of());
    long elapsed = (System.nanoTime() - started) / 1000000, reads = recordReads() - before;
    System.out.printf(
        "search: matching=%d returned=%d record_and_price_selects=%d elapsed_ms=%d%n",
        result.n("total"), result.rows("items").size(), reads, elapsed);
    assertTrue(result.n("total") > 1000);
    assertEquals(24, result.rows("items").size());
    assertTrue(reads > 0 && reads <= 6, "record/index SELECT count=" + reads);
  }

  @Test
  void inventoryReadCostOnSeededShop() {
    long before = recordReads();
    var result = office.inventory("s-voyage", 1, 20, "", false);
    long reads = recordReads() - before;
    System.out.printf(
        "shop inventory: matching=%d returned=%d measured_selects=%d%n",
        result.n("total"), result.rows("items").size(), reads);
    assertTrue(result.n("total") > 0);
    assertTrue(reads > 0 && reads <= 5, "库存查询次数=" + reads);
  }
}
