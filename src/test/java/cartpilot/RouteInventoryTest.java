package cartpilot;

import static org.junit.jupiter.api.Assertions.*;

import java.nio.file.*;
import java.util.*;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.core.io.ClassPathResource;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.web.servlet.mvc.method.annotation.RequestMappingHandlerMapping;
import org.springframework.web.util.ServletRequestPathUtils;

/** 将上游公开网关的注册表与 Spring 启动后的路由表比对，业务语义由独立回归验证。 */
@SpringBootTest(
    properties = "spring.datasource.url=jdbc:h2:mem:routeInventory;DATABASE_TO_LOWER=TRUE")
class RouteInventoryTest {
  @Autowired RequestMappingHandlerMapping handlers;

  @Test
  void compareFrozenGatewayRoutes() throws Exception {
    List<String> baseline;
    try (var in = new ClassPathResource("upstream-routes.tsv").getInputStream()) {
      baseline =
          new String(in.readAllBytes(), java.nio.charset.StandardCharsets.UTF_8)
              .lines()
              .filter(l -> !l.startsWith("#"))
              .toList();
    }
    var report = new ArrayList<String>();
    report.add("role\tmethod\tupstream_path\tupstream_source\tspring_handler\tmatched_pattern");
    Map<String, Integer> mapped = new TreeMap<>(), total = new TreeMap<>();
    for (var row : baseline) {
      String[] c = row.split("\t");
      String url =
          "/api/"
              + c[0]
              + "/v1"
              + c[2].replaceAll("\\{[^}]+}", "cartpilot-example").replaceAll("\\*\\w+", "example");
      var req = new MockHttpServletRequest(c[1], url);
      ServletRequestPathUtils.parseAndCache(req);
      org.springframework.web.servlet.HandlerExecutionChain handler;
      try {
        handler = handlers.getHandler(req);
      } catch (org.springframework.web.HttpRequestMethodNotSupportedException absent) {
        handler = null;
      }
      String name =
          handler == null
              ? "MISSING"
              : ((org.springframework.web.method.HandlerMethod) handler.getHandler())
                  .getShortLogMessage();
      String pattern =
          Objects.toString(
              req.getAttribute(
                  org.springframework.web.servlet.HandlerMapping.BEST_MATCHING_PATTERN_ATTRIBUTE),
              "");
      boolean exact = handler != null && explicitRoute("/api/" + c[0] + "/v1" + c[2], pattern);
      report.add(
          row + "\t" + (handler != null && !exact ? "FALLBACK: " : "") + name + "\t" + pattern);
      total.merge(c[0], 1, Integer::sum);
      if (exact) mapped.merge(c[0], 1, Integer::sum);
    }
    var target = Path.of("target", "acceptance", "gateway-routes.tsv");
    Files.createDirectories(target.getParent());
    Files.write(target, report);
    assertEquals(Set.of("buyer", "merchant", "admin"), mapped.keySet());
    assertEquals(Map.of("buyer", 98, "merchant", 94, "admin", 100), total);
    assertEquals(total, mapped, "已迁移路由发生回退，见 " + target);
    System.out.println(
        "Gateway inventory, mapped=" + mapped + ", upstream=" + total + ", report=" + target);
  }

  // 静态路径误入 /{id} 时只能证明分派成功，不能计为已迁移的静态接口。
  static boolean explicitRoute(String upstream, String pattern) {
    String[] expected = upstream.split("/"), actual = pattern.split("/");
    if (expected.length != actual.length) return false;
    for (int i = 0; i < expected.length; i++) {
      if (actual[i].equals(expected[i])) continue;
      if (expected[i].startsWith("{") || expected[i].startsWith("*")) {
        if (actual[i].startsWith("{") || actual[i].startsWith("*")) continue;
        return false;
      }
      if (actual[i].startsWith("{") && actual[i].endsWith("}") && actual[i].contains(":")) {
        String regex = actual[i].substring(actual[i].indexOf(':') + 1, actual[i].length() - 1);
        if (expected[i].matches(regex)) continue;
      }
      return false;
    }
    return true;
  }

  @Test
  void distinguishesLiteralRoutesFromIdentifiers() {
    assertFalse(explicitRoute("/api/merchant/v1/products/skus", "/api/merchant/v1/products/{id}"));
    assertTrue(
        explicitRoute(
            "/api/merchant/v1/orders/{no}/approve",
            "/api/{side:buyer|merchant}/v1/orders/{id}/{action:approve|cancel}"));
  }
}
