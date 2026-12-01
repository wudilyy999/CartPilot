package cartpilot;

import static cartpilot.Doc.*;

import java.nio.ByteBuffer;
import java.security.*;
import java.time.*;
import java.util.*;
import javax.crypto.*;
import javax.crypto.spec.*;

final class Credentials {
  private Credentials() {}

  static Doc password(String value) {
    if (value == null || value.length() < 8 || value.length() > 128) throw Fault.bad("password");
    byte[] salt = new byte[16];
    new SecureRandom().nextBytes(salt);
    return d(
        "salt",
        Base64.getEncoder().encodeToString(salt),
        "hash",
        Base64.getEncoder().encodeToString(derive(value, salt)));
  }

  static boolean matches(String value, Doc saved) {
    if (value == null || value.length() > 128 || !saved.containsKey("hash")) return false;
    return MessageDigest.isEqual(
        Base64.getDecoder().decode(saved.s("hash")),
        derive(value, Base64.getDecoder().decode(saved.s("salt"))));
  }

  private static byte[] derive(String value, byte[] salt) {
    var spec = new PBEKeySpec(value.toCharArray(), salt, 210000, 256);
    try {
      return SecretKeyFactory.getInstance("PBKDF2WithHmacSHA512").generateSecret(spec).getEncoded();
    } catch (GeneralSecurityException e) {
      throw new IllegalStateException(e);
    } finally {
      spec.clearPassword();
    }
  }

  static long totpStep(String secret, String code, Instant now) {
    if (secret.isBlank() || !code.matches("[0-9]{6}")) return -1;
    String alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
    String normalized = secret.replace(" ", "").replace("=", "").toUpperCase(Locale.ROOT);
    var bytes = new java.io.ByteArrayOutputStream();
    int buffer = 0, bits = 0;
    for (char ch : normalized.toCharArray()) {
      int digit = alphabet.indexOf(ch);
      if (digit < 0) return -1;
      buffer = (buffer << 5) | digit;
      bits += 5;
      if (bits >= 8) {
        bits -= 8;
        bytes.write(buffer >> bits);
      }
    }
    if (bytes.size() < 16) return -1;
    try {
      Mac mac = Mac.getInstance("HmacSHA1");
      mac.init(new SecretKeySpec(bytes.toByteArray(), "HmacSHA1"));
      long step = now.getEpochSecond() / 30;
      for (long i = step - 1; i <= step + 1; i++) {
        byte[] digest = mac.doFinal(ByteBuffer.allocate(8).putLong(i).array());
        int offset = digest[digest.length - 1] & 15;
        int n = ByteBuffer.wrap(digest, offset, 4).getInt() & 0x7fffffff;
        if (Auth.equal(String.format(Locale.ROOT, "%06d", n % 1000000), code)) return i;
      }
      return -1;
    } catch (GeneralSecurityException e) {
      throw new IllegalStateException(e);
    }
  }
}
