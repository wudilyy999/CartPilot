package cartpilot;

import static cartpilot.Doc.*;

import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.security.*;
import java.time.Instant;
import java.util.*;
import org.springframework.http.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/merchant/v1")
class Images {
  static final String PUBLIC_PATH = "/api/merchant/v1/uploads/objects/";
  private static final int LIMIT = 5 * 1024 * 1024;
  private final Store db;

  Images(Store db) {
    this.db = db;
  }

  record Asset(String type, byte[] content) {}

  @PostMapping("/uploads/presign")
  @ResponseStatus(HttpStatus.CREATED)
  Doc presign(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "image-reserve",
        key,
        b,
        () -> {
          int length = Shipping.bounded(b, "size", 1, LIMIT);
          String type = media(b.need("content_type"));
          String id = id();
          db.put(
              "upload",
              owner,
              id,
              d(
                  "size",
                  length,
                  "type",
                  type,
                  "expires_at",
                  Instant.now().plusSeconds(300).toString()));
          return d(
              "object_key",
              id,
              "method",
              "PUT",
              "headers",
              d("Content-Type", type),
              "upload_url",
              "/api/merchant/v1/uploads/content/" + id,
              "url",
              PUBLIC_PATH + id);
        });
  }

  @PutMapping("/uploads/content/{id}")
  @ResponseStatus(HttpStatus.CREATED)
  Doc upload(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestHeader("Idempotency-Key") String key,
      HttpServletRequest request)
      throws IOException {
    var ticket = db.one("upload", owner, id);
    byte[] bytes = read(request, ticket.n("size"));
    String type = media(request.getContentType());
    if (bytes.length != ticket.n("size") || !type.equals(ticket.s("type")))
      throw Fault.bad("图片大小或格式");
    return db.once(
        owner,
        "upload/" + id,
        key,
        identity(type, bytes),
        () -> {
          if (!Instant.parse(ticket.s("expires_at")).isAfter(Instant.now()))
            throw Fault.conflict("上传凭证已过期");
          if (exists(owner, id, "product")) throw Fault.conflict("图片已写入");
          persist(owner, id, "product", type, bytes);
          return d("object_key", id, "size", bytes.length);
        });
  }

  @GetMapping("/uploads/objects/{id}")
  ResponseEntity<byte[]> view(@PathVariable String id) {
    var asset = load(null, id, "product");
    return ResponseEntity.ok()
        .header("X-Content-Type-Options", "nosniff")
        .header("Cache-Control", "public, max-age=31536000, immutable")
        .contentType(MediaType.parseMediaType(asset.type()))
        .body(asset.content());
  }

  @PostMapping("/onboarding/licenses")
  @ResponseStatus(HttpStatus.CREATED)
  Doc license(
      @RequestAttribute String owner,
      @RequestHeader("Idempotency-Key") String key,
      HttpServletRequest request)
      throws IOException {
    String type = media(request.getContentType());
    byte[] bytes = read(request, LIMIT);
    return db.once(
        owner,
        "license",
        key,
        identity(type, bytes),
        () -> {
          String id = id();
          persist(owner, id, "license", type, bytes);
          return d("key", id);
        });
  }

  @GetMapping("/onboarding/licenses/{id}")
  Doc licenseView(@RequestAttribute String owner, @PathVariable String id) {
    var asset = load(owner, id, "license");
    return d(
        "content_type",
        asset.type(),
        "base64",
        Base64.getEncoder().encodeToString(asset.content()));
  }

  private Asset load(String owner, String id, String kind) {
    String sql = "select media_type,content from image_assets where id=? and kind=?";
    Object[] args = {id, kind};
    if (owner != null) {
      sql += " and owner=?";
      args = new Object[] {id, kind, owner};
    }
    return db.sql.query(sql, (r, i) -> new Asset(r.getString(1), r.getBytes(2)), args).stream()
        .findFirst()
        .orElseThrow(Fault::missing);
  }

  boolean exists(String owner, String id, String kind) {
    return db.sql.queryForObject(
            "select count(*) from image_assets where owner=? and id=? and kind=?",
            Integer.class,
            owner,
            id,
            kind)
        == 1;
  }

  void requireProductImage(String owner, String image) {
    if (image.startsWith(PUBLIC_PATH)) {
      if (!exists(owner, image.substring(PUBLIC_PATH.length()), "product")) throw Fault.missing();
    } else if (!image.matches("[A-Za-z0-9_-]+|/?(?:products|media|placeholder)/[A-Za-z0-9_./-]+")
        || image.contains("..")) throw Fault.bad("images");
  }

  private void persist(String owner, String id, String kind, String type, byte[] bytes) {
    db.sql.update(
        "insert into image_assets(id,owner,kind,media_type,content) values(?,?,?,?,?)",
        id,
        owner,
        kind,
        type,
        bytes);
  }

  private static Doc identity(String type, byte[] bytes) {
    try {
      return d(
          "type",
          type,
          "digest",
          HexFormat.of().formatHex(MessageDigest.getInstance("SHA-512").digest(bytes)));
    } catch (NoSuchAlgorithmException e) {
      throw new IllegalStateException(e);
    }
  }

  private static byte[] read(HttpServletRequest request, int max) throws IOException {
    if (request.getContentLengthLong() > max) throw Fault.bad("文件长度");
    byte[] bytes = request.getInputStream().readNBytes(max + 1);
    if (bytes.length < 1 || bytes.length > max) throw Fault.bad("文件长度");
    String type = media(request.getContentType());
    boolean valid =
        switch (type) {
          case "image/png" -> starts(bytes, 0, 0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a);
          case "image/jpeg" -> starts(bytes, 0, 0xff, 0xd8, 0xff);
          default -> starts(bytes, 0, 82, 73, 70, 70) && starts(bytes, 8, 87, 69, 66, 80);
        };
    if (!valid) throw Fault.bad("图片格式");
    return bytes;
  }

  private static String media(String type) {
    if (type == null || !Set.of("image/png", "image/jpeg", "image/webp").contains(type))
      throw Fault.bad("content_type");
    return type;
  }

  private static boolean starts(byte[] bytes, int offset, int... prefix) {
    if (bytes.length < offset + prefix.length) return false;
    for (int i = 0; i < prefix.length; i++)
      if (Byte.toUnsignedInt(bytes[offset + i]) != prefix[i]) return false;
    return true;
  }
}
