package cartpilot;

import static cartpilot.Doc.*;
import static org.junit.jupiter.api.Assertions.*;

import com.sun.net.httpserver.HttpServer;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.time.Duration;
import java.util.*;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class CapacityClientTest {
  @TempDir Path directory;

  @Test
  void uncertainOrderUsesTheOriginalIntentBeforeTheClientStartsAnotherQuote() throws Exception {
    var requests = new ArrayList<String>();
    var original = d("checkout_session_id", "synthetic-checkout", "version", "1");
    var server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
    server.createContext(
        "/",
        exchange -> {
          requests.add(exchange.getRequestMethod() + " " + exchange.getRequestURI().getPath());
          Doc response;
          if (exchange.getRequestMethod().equals("GET")) response = d("status", "not_found");
          else {
            assertEquals("original-key", exchange.getRequestHeaders().getFirst("Idempotency-Key"));
            assertEquals(
                original,
                parse(
                    new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8)));
            response = d("trade_no", "owned-trade");
          }
          byte[] bytes = json(response).getBytes(StandardCharsets.UTF_8);
          exchange.getResponseHeaders().add("Content-Type", "application/json");
          exchange.sendResponseHeaders(200, bytes.length);
          exchange.getResponseBody().write(bytes);
          exchange.close();
        });
    server.start();
    try (var capacity = new Capacity(directory, 3)) {
      capacity.base = "http://127.0.0.1:" + server.getAddress().getPort();
      capacity.stage = "checkout-soak-2";
      var first = new Capacity.Reply(0, "TIMEOUT", d(), 0, 1);
      var attempt =
          new Capacity.Attempt(
              new Capacity.Buyer(0, "synthetic-buyer", "local-token"),
              "sku",
              "original-key",
              original,
              first,
              "submit",
              0);
      assertTrue(
          capacity.resolveDuringLoad(attempt, System.nanoTime() + Duration.ofSeconds(5).toNanos()));
      assertEquals(
          List.of("GET /api/buyer/v1/orders/by-request/original-key", "POST /api/buyer/v1/orders"),
          requests);
      assertEquals("TIMEOUT", attempt.first().code());
      assertFalse(capacity.resolveDuringLoad(attempt, System.nanoTime() - 1));
      assertEquals(2, requests.size());
      assertEquals(
          1, capacity.meters.get("checkout-soak-2/load-recovery").report().n("responses_2xx"));
    } finally {
      server.stop(0);
    }
  }
}
