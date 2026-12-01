package cartpilot;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.Instant;
import java.util.*;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.*;

@SpringBootApplication
public class CartPilot {
  public static void main(String[] args) {
    SpringApplication.run(CartPilot.class, args);
  }
}

class Doc extends LinkedHashMap<String, Object> {
  static final ObjectMapper JSON = new ObjectMapper();

  static Doc d(Object... pairs) {
    var out = new Doc();
    for (int i = 0; i < pairs.length; i += 2) out.put((String) pairs[i], pairs[i + 1]);
    return out;
  }

  static String id() {
    return UUID.randomUUID().toString();
  }

  static String now() {
    return Instant.now().toString();
  }

  String s(String key) {
    return Objects.toString(get(key), "");
  }

  String need(String key) {
    String v = s(key).strip();
    if (v.isEmpty() || v.length() > 2000) throw Fault.bad(key);
    return v;
  }

  int n(String key) {
    try {
      return Integer.parseInt(s(key));
    } catch (NumberFormatException e) {
      throw Fault.bad(key);
    }
  }

  List<Doc> rows(String key) {
    return JSON.convertValue(getOrDefault(key, List.of()), new TypeReference<List<Doc>>() {});
  }

  Doc obj(String key) {
    return JSON.convertValue(get(key), Doc.class);
  }

  Doc with(Object... pairs) {
    var out = d();
    out.putAll(this);
    out.putAll(d(pairs));
    return out;
  }

  static String json(Object o) {
    try {
      return JSON.writeValueAsString(o);
    } catch (Exception e) {
      throw new IllegalStateException(e);
    }
  }

  static Doc parse(String s) {
    try {
      return JSON.readValue(s, Doc.class);
    } catch (Exception e) {
      throw new IllegalStateException(e);
    }
  }

  static Doc items(Object rows) {
    return d("items", rows, "has_more", false);
  }
}

class Fault extends RuntimeException {
  final int status;
  final String code;

  Fault(int status, String code, String message) {
    super(message);
    this.status = status;
    this.code = code;
  }

  static Fault bad(String field) {
    return new Fault(422, "INVALID_ARGUMENT", "参数无效：" + field);
  }

  static Fault missing() {
    return new Fault(404, "NOT_FOUND", "记录不存在");
  }

  static Fault conflict(String text) {
    return new Fault(409, "CONFLICT", text);
  }
}

@RestControllerAdvice
class Errors {
  @ExceptionHandler(Fault.class)
  ResponseEntity<Doc> error(Fault e) {
    return ResponseEntity.status(e.status)
        .body(
            Doc.d(
                "code",
                e.code,
                "message",
                e.getMessage(),
                "retryable",
                false,
                "request_id",
                Doc.id()));
  }
}
