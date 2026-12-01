package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1/dashboard/todos")
class AdminTodos {
  final Store db;

  AdminTodos(Store db) {
    this.db = db;
  }

  @GetMapping
  Doc list(
      @RequestParam(defaultValue = "open") String status,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    if (!Set.of("all", "open", "done").contains(status)) throw Fault.bad("status");
    return Backoffice.page(
        db.list("ops-todo", "platform").stream()
            .filter(row -> status.equals("all") || status.equals(row.s("status")))
            .sorted(Comparator.comparing((Doc row) -> row.s("created_at")).reversed())
            .toList(),
        page,
        size);
  }

  @PostMapping
  Doc create(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "ops-todo",
        key,
        body,
        () -> {
          String id = id(),
              title = Shipping.text(body, "title", 160),
              description = body.s("description");
          if (description.length() > 500) throw Fault.bad("description");
          return db.put(
              "ops-todo",
              "platform",
              id,
              d(
                  "id",
                  id,
                  "title",
                  title,
                  "description",
                  description,
                  "status",
                  "open",
                  "created_at",
                  now(),
                  "created_by",
                  owner));
        });
  }

  @PostMapping("/{id}/complete")
  Doc complete(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "complete-todo/" + id,
        key,
        d(),
        () -> {
          var todo = db.one("ops-todo", "platform", id);
          if (!todo.s("status").equals("open")) throw Fault.conflict("待办已完成");
          return db.put(
              "ops-todo",
              "platform",
              id,
              todo.with("status", "done", "completed_at", now(), "completed_by", owner));
        });
  }
}
