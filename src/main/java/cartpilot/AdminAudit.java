package cartpilot;

import static cartpilot.Doc.*;

import jakarta.servlet.http.HttpServletRequest;
import java.time.*;
import java.time.format.DateTimeParseException;
import java.util.*;
import org.springframework.web.bind.annotation.*;
import org.springframework.web.context.request.*;
import org.springframework.web.servlet.HandlerMapping;

@RestController
class AdminAudit {
  private static final String RECORDED = "cartpilot.auditRecorded";
  final Store db;

  AdminAudit(Store db) {
    this.db = db;
  }

  static void committed(Store db, boolean replay) {
    if (RequestContextHolder.getRequestAttributes() instanceof ServletRequestAttributes state)
      record(db, state.getRequest(), replay ? "重复请求复用回执" : "操作已提交", true);
  }

  static void record(Store db, HttpServletRequest request, String summary, boolean success) {
    if (request.getAttribute(RECORDED) != null
        || request.getAttribute("permission") == null
        || request.getMethod().equals("GET") && success) return;
    String pattern =
        Objects.toString(request.getAttribute(HandlerMapping.BEST_MATCHING_PATTERN_ATTRIBUTE), "");
    String actor = Objects.toString(request.getAttribute("actor"), "");
    if (actor.isEmpty() || pattern.isBlank()) return;
    var target = pattern;
    if (request.getAttribute(HandlerMapping.URI_TEMPLATE_VARIABLES_ATTRIBUTE)
        instanceof Map<?, ?> vars) {
      for (String field : List.of("id", "no", "shopId")) {
        String value = Objects.toString(vars.get(field), "");
        if (value.matches("[A-Za-z0-9_-]{1,64}")) target = target.replace("{" + field + "}", value);
      }
    }
    String id = id();
    // 只记录路由、资源引用和结果，凭据与请求正文不进入运营台。
    db.put(
        "admin-audit",
        "platform",
        id,
        d(
            "id",
            id,
            "actor",
            actor,
            "time",
            now(),
            "permission",
            request.getAttribute("permission"),
            "summary",
            summary,
            "target",
            request.getMethod() + " " + target,
            "result",
            success ? "succeeded" : "failed",
            "ip",
            request.getRemoteAddr()));
    request.setAttribute(RECORDED, true);
  }

  @GetMapping("/api/admin/v1/system/audit-logs")
  Doc logs(
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size,
      @RequestParam Map<String, String> query) {
    String actor = query.getOrDefault("actor", ""), filter = query.getOrDefault("action", "");
    Instant from, to;
    try {
      from =
          query.getOrDefault("from", "").isBlank() ? Instant.MIN : Instant.parse(query.get("from"));
      to = query.getOrDefault("to", "").isBlank() ? Instant.MAX : Instant.parse(query.get("to"));
    } catch (DateTimeParseException invalid) {
      throw Fault.bad("审计时间");
    }
    if (from.isAfter(to)) throw Fault.bad("时间区间");
    var rows =
        db.list("admin-audit", "platform").stream()
            .filter(
                row ->
                    row.s("actor").contains(actor)
                        && (row.s("permission").contains(filter)
                            || row.s("summary").contains(filter)
                            || row.s("target").contains(filter)))
            .filter(
                row -> {
                  Instant at = Instant.parse(row.s("time"));
                  return !at.isBefore(from) && !at.isAfter(to);
                })
            .sorted(Comparator.comparing((Doc r) -> Instant.parse(r.s("time"))).reversed())
            .toList();
    return Backoffice.page(rows, page, size);
  }
}
