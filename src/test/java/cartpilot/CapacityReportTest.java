package cartpilot;

import static cartpilot.Doc.*;
import static org.junit.jupiter.api.Assertions.*;

import java.nio.file.*;
import java.util.*;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class CapacityReportTest {
  static Capacity.Reply reply(int status, String code, long start, long end) {
    return new Capacity.Reply(status, code, d(), start, end);
  }

  @Test
  void everyPhaseUsesItsOwnWindowAndNearestRankPercentiles() {
    var meter = new Capacity.Meter();
    meter.peak.set(1);
    meter.samples.add(reply(200, "OK", 1_000_000_000L, 1_100_000_000L));
    meter.samples.add(reply(0, "TIMEOUT", 2_000_000_000L, 2_400_000_000L));
    var report = meter.report();
    assertEquals(1.4, CapacityReport.number(report, "measured_seconds"), 1e-9);
    assertEquals(2 / 1.4, CapacityReport.number(report, "request_rps"), 1e-9);
    assertEquals(400, CapacityReport.number(report, "p95_ms"));
    assertEquals(1, report.n("timeouts"));
    var rows =
        List.of(
            new CapacityReport.Sample(
                "x", "submit", 0, 0, 1, 1_000_000_000L, 1_100_000_000L, 200, "OK", ""),
            new CapacityReport.Sample(
                "x", "submit", 1, 0, 1, 2_000_000_000L, 2_400_000_000L, 0, "TIMEOUT", ""));
    assertDoesNotThrow(() -> CapacityReport.verifyPhase(report, rows));
    for (String metric :
        List.of("request_rps", "p99_ms", "client_peak_in_flight", "responses_2xx", "requests")) {
      var changed = report.with(metric, CapacityReport.number(report, metric) + 1);
      assertThrows(AssertionError.class, () -> CapacityReport.verifyPhase(changed, rows), metric);
    }
    assertThrows(
        AssertionError.class, () -> CapacityReport.verifyPhase(report, List.of(rows.getFirst())));
  }

  @Test
  void failureClassificationNeverMasksExplicitServerBusinessOrParsingErrors() {
    assertDoesNotThrow(() -> Capacity.acceptable(reply(0, "TIMEOUT", 0, 1), false, false));
    assertDoesNotThrow(() -> Capacity.acceptable(reply(0, "TRANSPORT", 0, 1), false, false));
    assertDoesNotThrow(
        () ->
            Capacity.acceptable(
                new Capacity.Reply(409, "CONFLICT", d("message", "价格或库存已变更"), 0, 1), true, false));
    assertDoesNotThrow(() -> Capacity.acceptable(reply(409, "SOLD_OUT", 0, 1), false, true));
    for (var r :
        List.of(
            reply(500, "HTTP_ERROR", 0, 1),
            reply(404, "NOT_FOUND", 0, 1),
            reply(409, "CONFLICT", 0, 1),
            reply(200, "INVALID_RESPONSE", 0, 1),
            reply(0, "INTERRUPTED", 0, 1)))
      assertThrows(AssertionError.class, () -> Capacity.acceptable(r, true, true));
  }

  @Test
  void rawConcurrencyIsComputedFromIntervalsAndMalformedRowsAreRejected() {
    var rows =
        List.of(
            CapacityReport.sample("x,submit,0,0,1,10,50,200,OK,t1"),
            CapacityReport.sample("x,submit,1,0,1,20,40,200,OK,t2"),
            CapacityReport.sample("x,submit,2,0,1,50,60,0,TIMEOUT,"));
    assertEquals(2, CapacityReport.peak(rows));
    assertThrows(AssertionError.class, () -> CapacityReport.sample("incomplete"));
    assertThrows(
        AssertionError.class, () -> CapacityReport.sample("x,submit,0,0,1,50,10,200,OK,t1"));
    assertEquals(0, Capacity.percentile(new long[0], .99));
    assertEquals(4, Capacity.percentile(new long[] {1, 2, 3, 4}, .99));
  }

  @TempDir Path directory;

  @Test
  void independentVerifierRejectsMissingStagesRawRowsAndFailedTerminals() throws Exception {
    var meter = new Capacity.Meter();
    meter.peak.set(2);
    meter.samples.add(reply(200, "OK", 10, 50));
    meter.samples.add(reply(200, "OK", 20, 40));
    var status =
        d(
            "state",
            "passed",
            "error",
            null,
            "run",
            "test-run",
            "completed_stages",
            1,
            "requests_recorded",
            2);
    var stage =
        d(
            "scenario",
            "cancel-2",
            "offered_concurrency",
            2,
            "measurement_start_ns",
            9,
            "measurement_end_ns",
            51,
            "measured_seconds",
            42 / 1e9,
            "phases",
            d("cancel", meter.report()),
            "audit",
            d("stock_restored", true, "order_audit_files", List.of("cancel-2-closed-1-audit.csv")));
    Files.writeString(
        directory.resolve("environment.json"),
        json(
            d(
                "run",
                "test-run",
                "source_commit",
                "test-commit",
                "backend_separate_process",
                true)));
    Files.writeString(
        directory.resolve("execution-status.json"),
        json(d("state", "passed", "driver_exit_code", 0)));
    Files.writeString(directory.resolve("status.json"), json(status));
    Files.writeString(
        directory.resolve("plan.json"),
        json(d("sizes", List.of(2), "scenarios", List.of("cancel"), "duration_seconds", 1)));
    Files.writeString(
        directory.resolve("summary.json"), json(d("run", "test-run", "stages", List.of(stage))));
    String requests =
        "stage,phase,buyer,sequence,attempt,start_ns,end_ns,http_status,code,reference\n"
            + "cancel-2,cancel,0,0,1,10,50,200,OK,t1\ncancel-2,cancel,1,0,1,20,40,200,OK,t2\n";
    Files.writeString(directory.resolve("requests.csv"), requests);
    Files.writeString(
        directory.resolve("resources.csv"),
        "at,stage,app_cpu_ns,driver_heap_used_bytes,host_available_memory_bytes,client_in_flight\n"
            + "x,cancel-2,1,1,1,1\n");
    Files.writeString(directory.resolve("gc.log"), "synthetic GC fixture");
    Path audit = directory.resolve("cancel-2-closed-1-audit.csv");
    Files.writeString(
        audit,
        "trade,order,sku,state,line_quantity,reserve_entries,release_entries,paid_entries,flash\n"
            + "t1,o1,s1,closed,1,1,1,0,false\n"
            + "t2,o2,s2,closed,1,1,1,0,false\n");
    assertEquals("passed", CapacityReport.verify(directory).s("state"));
    Files.writeString(directory.resolve("status.json"), json(status.with("state", "failed")));
    assertThrows(AssertionError.class, () -> CapacityReport.verify(directory));
    Files.writeString(directory.resolve("status.json"), json(status));
    Files.writeString(
        directory.resolve("summary.json"), json(d("run", "test-run", "stages", List.of())));
    assertThrows(AssertionError.class, () -> CapacityReport.verify(directory));
    Files.writeString(
        directory.resolve("summary.json"), json(d("run", "test-run", "stages", List.of(stage))));
    Files.writeString(
        directory.resolve("requests.csv"),
        requests.lines().limit(2).reduce("", (a, b) -> a + b + "\n"));
    assertThrows(AssertionError.class, () -> CapacityReport.verify(directory));
    Files.writeString(directory.resolve("requests.csv"), requests);
    Files.delete(audit);
    assertThrows(java.io.IOException.class, () -> CapacityReport.verify(directory));
  }

  @Test
  void meterDoesNotRetainBusinessBodies() {
    var meter = new Capacity.Meter();
    meter.enter();
    var result = new Capacity.Reply(200, "OK", d("private_body", "synthetic"), 0, 10);
    meter.leave(result);
    assertTrue(meter.samples.peek().body().isEmpty());
    assertEquals("synthetic", result.body().s("private_body"));
    assertEquals(1, meter.report().n("responses_2xx"));
  }

  @Test
  void recordAuditsUseBoundedQueriesRestrictedToTheRequestedBusinessKeys() throws Exception {
    try (var capacity = new Capacity(directory.resolve("bounded"), 3)) {
      capacity.sql = org.mockito.Mockito.mock(org.springframework.jdbc.core.JdbcTemplate.class);
      var keys = new HashSet<String>();
      for (int i = 0; i < 600; i++) keys.add("key-" + i);
      capacity.selectedRecords("receipt", keys);
      var calls = org.mockito.Mockito.mockingDetails(capacity.sql).getInvocations();
      assertEquals(3, calls.size());
      for (var call : calls) {
        assertTrue(call.getArgument(0, String.class).contains("where kind=? and id in ("));
        var parameters = (Object[]) call.getRawArguments()[2];
        assertEquals("receipt", parameters[0]);
        assertTrue(parameters.length <= 257);
        for (int i = 1; i < parameters.length; i++) assertTrue(keys.contains(parameters[i]));
      }
    }
  }
}
