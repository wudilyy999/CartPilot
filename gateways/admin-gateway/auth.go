package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/password"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	accessTTL  = 10 * time.Minute
	sessionTTL = 24 * time.Hour
	loginLock  = 15 * time.Minute
)

type identity struct {
	signer     *auth.Signer
	verifier   *auth.Verifier
	totpCipher cipher.AEAD
	dummyHash  string
}

type staffIdentity struct {
	id                   int64
	name, title, session string
	permissions          []string
}

func (s staffIdentity) allows(permission string) bool {
	return slices.Contains(s.permissions, permission)
}

func (a *app) configureAuth(signingKey, seedKey []byte) error {
	key, err := base64.StdEncoding.DecodeString(string(seedKey))
	if err != nil || len(key) != 32 {
		return errors.New("ADMIN_TOTP_KEY 须是 Base64 编码的 32 字节密钥")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	a.totpCipher, err = cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return err
	}
	if signingKey == nil {
		return nil
	} // 仅命令行录入不需要签发令牌。
	a.signer, err = auth.ParsePrivateKey(signingKey, "admin")
	if err != nil {
		return err
	}
	privPEM, _ := pem.Decode(signingKey)
	keyPair, err := x509.ParsePKCS8PrivateKey(privPEM.Bytes)
	if err != nil {
		return err
	}
	publicDER, err := x509.MarshalPKIXPublicKey(keyPair.(ed25519.PrivateKey).Public())
	if err != nil {
		return err
	}
	a.verifier, err = auth.ParsePublicKeys(auth.Admin, map[string][]byte{"admin": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER})})
	if err != nil {
		return err
	}
	a.dummyHash = password.Hash(base64.RawURLEncoding.EncodeToString(randBytes(32)), password.Default)
	return nil
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // Go 的 crypto/rand 在系统熵源故障时直接终止进程。
	return b
}

type accountEnrollment struct{ Username, Password, Seed, Name string }

var usernamePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{2,63}$`)
var initialPasswords = []string{"password", "changeme", "change-me", "admin", "voyacart", "qwerty", "123456", "letmein", "welcome", "default", "operator123"}

func validPassword(plain, username string) bool {
	if len(plain) > 256 || utf8.RuneCountInString(plain) < 16 || strings.TrimSpace(plain) != plain {
		return false
	}
	lower := strings.ToLower(plain)
	for _, v := range initialPasswords {
		if strings.HasPrefix(lower, v) {
			return false
		}
	}
	return !strings.Contains(lower, username) && strings.Trim(lower, string([]rune(lower)[0])) != ""
}

func (a *app) enroll(ctx context.Context, in accountEnrollment, root bool) error {
	username := strings.ToLower(strings.TrimSpace(in.Username))
	if !usernamePattern.MatchString(username) || !validPassword(in.Password, username) {
		return errs.Invalid("账号格式无效或密码不足 16 字符、含账号名或常见初始密码")
	}
	seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(in.Seed)))
	if err != nil || len(seed) < 20 || len(seed) > 64 || slices.Equal(seed, make([]byte, len(seed))) {
		return errs.Invalid("TOTP 密钥须由安全随机源生成，使用无填充 Base32 编码，解码后 20–64 字节")
	}
	encrypted := a.totpCipher.Seal(nil, nil, seed, []byte(username))
	hash := password.Hash(in.Password, password.Default)
	return store.Tx(ctx, a.db, func(tx *sql.Tx) error {
		var id int64
		if root {
			if !textSize(in.Name, 1, 80) {
				return errs.InvalidField("name", "管理员姓名须为 1–80 字符")
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO admin_staff(username,name,title,status,root_marker,password_hash,totp_seed) VALUES(?,?,'系统管理员','active',1,?,?)`,
				username, strings.TrimSpace(in.Name), hash, encrypted)
			if store.IsDuplicate(err) {
				return errs.Conflict("bootstrap_exists")
			}
			if err != nil {
				return err
			}
			id, err = res.LastInsertId()
			if err != nil {
				return err
			}
		} else {
			err := tx.QueryRowContext(ctx, `SELECT id FROM admin_staff WHERE username=? AND status='pending' FOR UPDATE`, username).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			}
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE admin_staff SET password_hash=?,totp_seed=?,status='active' WHERE id=?`, hash, encrypted, id); err != nil {
				return err
			}
		}
		r := request{id: uuid.NewString(), staff: staffIdentity{id: id, name: username}, permission: "system:staff:enroll", target: sid(id), route: "CLI enroll"}
		_, err := r.insertAudit(ctx, tx, "succeeded", "", "", "")
		return err
	})
}

func (a *app) authenticate(ctx context.Context, header string) (staffIdentity, error) {
	var s staffIdentity
	raw, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || len(raw) > 2048 {
		return s, errs.Unauthenticated
	}
	claims, err := a.verifier.Verify(raw)
	if err != nil {
		return s, errs.Unauthenticated
	}
	rows, err := a.db.QueryContext(ctx, `SELECT u.id,u.name,u.title,u.root_marker IS NOT NULL,r.permissions
FROM admin_staff u JOIN admin_session s ON s.staff_id=u.id
LEFT JOIN admin_staff_role sr ON sr.staff_id=u.id LEFT JOIN admin_role r ON r.id=sr.role_id
WHERE u.id=? AND s.id=? AND u.status='active' AND s.revoked=FALSE AND s.expires_at>UTC_TIMESTAMP(3)`, claims.UserID(), claims.SID)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	s.permissions = []string{}
	var root bool
	for rows.Next() {
		var grants []byte
		if err := rows.Scan(&s.id, &s.name, &s.title, &root, &grants); err != nil {
			return s, err
		}
		if grants == nil {
			continue
		}
		var role []string
		if err := json.Unmarshal(grants, &role); err != nil {
			return s, err
		}
		s.permissions = append(s.permissions, role...)
	}
	if err := rows.Err(); err != nil {
		return s, err
	}
	if s.id == 0 {
		return s, errs.Unauthenticated
	}
	s.session = claims.SID
	if root {
		s.permissions = allPermissions()
	} else {
		slices.Sort(s.permissions)
		s.permissions = slices.Compact(s.permissions)
	}
	return s, nil
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	TOTP     string `json:"totp"`
}

var loginFailed = errs.New(401, "INVALID_CREDENTIALS", "账号、密码或动态验证码不正确")
var locked = errs.New(429, "LOGIN_LOCKED", "尝试次数过多，请稍后再试")
var sixDigits = regexp.MustCompile(`^[0-9]{6}$`)

func (a *app) login(r *request) (any, error) {
	var in credentials
	if err := decode(r, &in); err != nil {
		return a.recordAuthFailure(r, err)
	}
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	if !usernamePattern.MatchString(in.Username) || len(in.Password) > 256 || !sixDigits.MatchString(in.TOTP) {
		return a.recordAuthFailure(r, loginFailed)
	}

	// IP 限流独立于账号锁，避免轮换用户名绕过口令校验的预算。
	ctx := r.Context()
	now := time.Now().UTC()
	var tooMany bool
	err := store.Tx(ctx, a.db, func(tx *sql.Tx) error {
		bucket := now.Unix() / int64(loginLock/time.Second)
		if _, err := tx.ExecContext(ctx, `INSERT INTO admin_login_rate(ip,bucket,attempts) VALUES(?,?,1)
ON DUPLICATE KEY UPDATE attempts=IF(bucket=?,LEAST(attempts+1,31),1),bucket=?`, r.ip, bucket, bucket, bucket); err != nil {
			return err
		}
		var attempts int
		if err := tx.QueryRowContext(ctx, `SELECT attempts FROM admin_login_rate WHERE ip=?`, r.ip).Scan(&attempts); err != nil {
			return err
		}
		tooMany = attempts > 30
		return nil
	})
	if err != nil {
		return nil, err
	}
	if tooMany {
		return a.recordAuthFailure(r, locked)
	}
	var out any
	var denied error
	err = store.Tx(ctx, a.db, func(tx *sql.Tx) error {
		var hash sql.NullString
		var seed []byte
		var last int64
		var failures int
		var lockUntil sql.NullTime
		var status string
		err := tx.QueryRowContext(ctx, `SELECT id,name,status,password_hash,totp_seed,last_totp,failures,locked_until FROM admin_staff WHERE username=? FOR UPDATE`, in.Username).
			Scan(&r.staff.id, &r.staff.name, &status, &hash, &seed, &last, &failures, &lockUntil)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if lockUntil.Valid && lockUntil.Time.After(now) {
			denied = locked
			return r.auditAuth(ctx, tx, denied)
		}
		encoded := a.dummyHash
		if status == "active" {
			encoded = hash.String
		}
		match, err := password.Verify(in.Password, encoded)
		if err != nil {
			return err
		}
		step, valid := int64(0), false
		if status == "active" && match && validPassword(in.Password, in.Username) {
			plain, err := a.totpCipher.Open(nil, nil, seed, []byte(in.Username))
			if err != nil {
				return err
			}
			step, valid = verifyTOTP(plain, in.TOTP, now, last)
		}
		if !valid {
			denied = loginFailed
			if status == "active" {
				if lockUntil.Valid {
					failures = 0
				}
				failures++
				var until any
				if failures >= 5 {
					until = now.Add(loginLock)
					denied = locked
				}
				if _, err := tx.ExecContext(ctx, `UPDATE admin_staff SET failures=?,locked_until=? WHERE id=?`, failures, until, r.staff.id); err != nil {
					return err
				}
			}
			return r.auditAuth(ctx, tx, denied)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE admin_staff SET failures=0,locked_until=NULL,last_totp=?,last_login_at=? WHERE id=?`, step, now, r.staff.id); err != nil {
			return err
		}
		r.staff.session = uuid.NewString()
		expires := now.Add(sessionTTL)
		if _, err := tx.ExecContext(ctx, `INSERT INTO admin_session(id,staff_id,expires_at) VALUES(?,?,?)`, r.staff.session, r.staff.id, expires); err != nil {
			return err
		}
		out, err = a.issue(ctx, tx, r.staff, now, expires)
		if err != nil {
			return err
		}
		return r.auditAuth(ctx, tx, nil)
	})
	if err != nil {
		return nil, err
	}
	return out, denied
}

func (a *app) recordAuthFailure(r *request, failure error) (any, error) {
	ctx, cancel := auditContext(r.Context())
	defer cancel()
	if err := r.auditAuth(ctx, a.db, failure); err != nil {
		return nil, err
	}
	return nil, failure
}

func (r *request) auditAuth(ctx context.Context, q store.Querier, failure error) error {
	result, code := "succeeded", ""
	if failure != nil {
		result, code = "failed", errorCode(failure)
	}
	_, err := r.insertAudit(ctx, q, result, code, "", "")
	return err
}

func (a *app) issue(ctx context.Context, tx *sql.Tx, staff staffIdentity, now, expires time.Time) (any, error) {
	ttl := min(accessTTL, expires.Sub(now))
	access, err := a.signer.Sign(auth.Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: sid(staff.id)}, Side: auth.Admin, SID: staff.session}, ttl)
	if err != nil {
		return nil, err
	}
	secret := randBytes(32)
	digest := sha256.Sum256(secret)
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_refresh_token(digest,session_id) VALUES(?,?)`, digest[:], staff.session); err != nil {
		return nil, err
	}
	return object{"access_token": access, "refresh_token": base64.RawURLEncoding.EncodeToString(secret), "expires_in": int64(ttl.Seconds())}, nil
}

func (a *app) refresh(r *request) (any, error) {
	var in struct {
		Token string `json:"refresh_token"`
	}
	if err := decode(r, &in); err != nil {
		return a.recordAuthFailure(r, err)
	}
	key, err := base64.RawURLEncoding.DecodeString(in.Token)
	if err != nil || len(key) != 32 {
		return a.recordAuthFailure(r, errs.Unauthenticated)
	}
	digest := sha256.Sum256(key)
	ctx := r.Context()
	now := time.Now().UTC()
	var out any
	var denied error
	err = store.Tx(ctx, a.db, func(tx *sql.Tx) error {
		var used, revoked bool
		var expiry time.Time
		err := tx.QueryRowContext(ctx, `SELECT s.id,u.id,u.name,t.consumed,s.revoked,s.expires_at
FROM admin_refresh_token t JOIN admin_session s ON t.session_id=s.id JOIN admin_staff u ON u.id=s.staff_id
WHERE t.digest=? AND u.status='active' FOR UPDATE`, digest[:]).Scan(&r.staff.session, &r.staff.id, &r.staff.name, &used, &revoked, &expiry)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (revoked || !expiry.After(now)) {
			denied = errs.Unauthenticated
			return r.auditAuth(ctx, tx, denied)
		}
		if err != nil {
			return err
		}
		if used {
			if _, err := tx.ExecContext(ctx, `UPDATE admin_session SET revoked=TRUE WHERE id=?`, r.staff.session); err != nil {
				return err
			}
			denied = errs.Unauthenticated
			return r.auditAuth(ctx, tx, denied)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE admin_refresh_token SET consumed=TRUE WHERE digest=?`, digest[:]); err != nil {
			return err
		}
		out, err = a.issue(ctx, tx, r.staff, now, expiry)
		if err != nil {
			return err
		}
		return r.auditAuth(ctx, tx, nil)
	})
	if err != nil {
		return nil, err
	}
	return out, denied
}

func (a *app) logout(r *request) (any, error) {
	_, err := r.q.ExecContext(r.Context(), `UPDATE admin_session SET revoked=TRUE WHERE id=?`, r.staff.session)
	return object{"ok": true}, err
}

func totpCode(seed []byte, step int64) string {
	msg := binary.BigEndian.AppendUint64(nil, uint64(step))
	mac := hmac.New(sha1.New, seed)
	mac.Write(msg)
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[offset:])&0x7fffffff)%1000000)
}

func verifyTOTP(seed []byte, code string, now time.Time, last int64) (int64, bool) {
	counter := now.Unix() / 30
	for _, step := range []int64{counter, counter - 1, counter + 1} {
		if step > last && subtle.ConstantTimeCompare([]byte(code), []byte(totpCode(seed, step))) == 1 {
			return step, true
		}
	}
	return 0, false
}

func textSize(value string, min, max int) bool {
	n := utf8.RuneCountInString(strings.TrimSpace(value))
	return n >= min && n <= max
}

func reason(r *request, value string) error {
	if !textSize(value, 1, 512) || utf8.RuneCountInString(value) > 512 {
		return errs.InvalidField("reason", "请提供 1–512 字符的原因")
	}
	r.reason = strings.TrimSpace(value)
	return nil
}
