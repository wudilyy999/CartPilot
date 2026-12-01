package cartpilot;

import static cartpilot.Doc.d;

import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class Availability {
  private final JdbcTemplate jdbc;

  Availability(JdbcTemplate jdbc) {
    this.jdbc = jdbc;
  }

  @GetMapping("/health")
  Doc live() {
    return d("service", "CartPilot", "status", "UP");
  }

  @GetMapping("/ready")
  ResponseEntity<Doc> ready() {
    try {
      jdbc.queryForObject("select id from write_guard where id=1", Integer.class);
      return ResponseEntity.ok(d("service", "CartPilot", "status", "READY"));
    } catch (DataAccessException unavailable) {
      return ResponseEntity.status(503).body(d("service", "CartPilot", "status", "UNAVAILABLE"));
    }
  }
}
