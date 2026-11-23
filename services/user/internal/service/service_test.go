package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

var (
	testPhone = "13812345678"
	testPwd   = "voyacart123"
)

func newService(t *testing.T) *Service {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	rdb, prefix := testkit.Redis(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyBytes, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	privatePEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes})
	signer, err := auth.ParsePrivateKey(privatePEM, "test")
	if err != nil {
		t.Fatal(err)
	}
	_ = pub
	var dataKey [32]byte
	if _, err := rand.Read(dataKey[:]); err != nil {
		t.Fatal(err)
	}
	var macKey [32]byte
	if _, err := rand.Read(macKey[:]); err != nil {
		t.Fatal(err)
	}
	box, err := pii.New(map[uint16][]byte{1: dataKey[:]}, 1, macKey[:])
	if err != nil {
		t.Fatal(err)
	}
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	return New(db, rdb, prefix, ids, signer, box, Config{
		AccessTTL: 15 * time.Minute, RefreshTTL: 30 * 24 * time.Hour, SMSCodeTTL: 5 * time.Minute,
		LockTTL: 15 * time.Minute, DevCode: true, MaxSessions: 10, MaxAddresses: 20,
	})
}

func sendCode(t *testing.T, s *Service, phone, scene string) string {
	t.Helper()
	resp, err := s.SendSmsCode(context.Background(), &user.SendSmsCodeReq{Phone: phone, Scene: scene})
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetDevCode()
}

func TestSmsLoginRegistersAndSession(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	code := sendCode(t, s, testPhone, "login")
	resp, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, SmsCode: &code, Device: "浏览器", Ip: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetProfile().GetPhoneMasked() != "138****5678" || resp.GetTokens().GetAccessToken() == "" {
		t.Fatalf("resp = %v", resp)
	}
	profile, err := s.GetProfile(ctx, &user.UserRef{UserId: resp.GetProfile().GetId()})
	if err != nil || profile.GetNickname() != "用户5678" {
		t.Fatalf("profile = %v, %v", profile, err)
	}
	if _, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, SmsCode: &code}); !hasCode(err, "SMS_CODE_INVALID") {
		t.Fatalf("重放验证码 err = %v", err)
	}
}

func TestSmsLoginReturnsCreateError(t *testing.T) {
	for _, code := range []uint16{1644, 1062} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			s := newService(t)
			ctx := t.Context()
			// 主键冲突和一般写入失败都不会生成当前手机号的账号。
			trigger := fmt.Sprintf("CREATE TRIGGER reject_new_account BEFORE INSERT ON user FOR EACH ROW SIGNAL SQLSTATE '45000' SET MYSQL_ERRNO=%d, MESSAGE_TEXT='fixture insert failure'", code)
			if _, err := s.db.ExecContext(ctx, trigger); err != nil {
				t.Fatal(err)
			}
			sms := sendCode(t, s, testPhone, "login")
			login, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, SmsCode: &sms})
			var dbErr *mysql.MySQLError
			if login != nil || !errors.As(err, &dbErr) || dbErr.Number != code {
				t.Fatalf("创建失败应保留数据库错误 %d 且不签发会话，响应 %v，错误 %v", code, login, err)
			}
			var accounts, events int
			if err := s.db.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM user), (SELECT COUNT(*) FROM outbox)").Scan(&accounts, &events); err != nil {
				t.Fatal(err)
			}
			if accounts != 0 || events != 0 {
				t.Fatalf("注册失败后留下账号 %d 个、事件 %d 条", accounts, events)
			}
		})
	}
}

func TestPasswordLoginLockout(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	code := sendCode(t, s, testPhone, "register")
	wrong := "wrong-password"
	pwd := testPwd
	created, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, SmsCode: &code, Password: &pwd, Register: true})
	if err != nil {
		t.Fatal(err)
	}
	uid := created.GetProfile().GetId()
	for i := 1; i <= 5; i++ {
		_, err = s.Login(ctx, &user.LoginReq{Phone: testPhone, Password: &wrong, CaptchaPassed: true})
		want := "CREDENTIALS_INVALID"
		if i == 5 {
			want = "ACCOUNT_LOCKED"
		}
		if !hasCode(err, want) {
			t.Fatalf("第 %d 次 err = %v, want %s", i, err, want)
		}
	}
	good := testPwd
	if _, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, Password: &good}); !hasCode(err, "ACCOUNT_LOCKED") {
		t.Fatalf("锁定后正确密码 err = %v", err)
	}
	_ = uid
}

func TestAddressesLimitAndSnapshot(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	code := sendCode(t, s, testPhone, "login")
	login, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, SmsCode: &code})
	if err != nil {
		t.Fatal(err)
	}
	uid := login.GetProfile().GetId()
	var firstID int64
	for i := range 20 {
		a, err := s.SaveAddress(ctx, &user.SaveAddressReq{UserId: uid, Receiver: "林知夏", Phone: &testPhone,
			Region: "上海市", Detail: fmt.Sprintf("浦东新区世纪大道 %d 号", i), IsDefault: i == 0})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			firstID = a.GetId()
		}
	}
	_, err = s.SaveAddress(ctx, &user.SaveAddressReq{UserId: uid, Receiver: "林知夏", Phone: &testPhone, Region: "上海市", Detail: "浦东新区世纪大道 99 号"})
	if !hasCode(err, "ADDRESS_LIMIT") {
		t.Fatalf("超限 err = %v", err)
	}
	list, err := s.ListAddresses(ctx, &user.UserRef{UserId: uid})
	if err != nil || len(list.GetItems()) != 20 {
		t.Fatalf("list = %v, %v", len(list.GetItems()), err)
	}
	defaults := 0
	for _, a := range list.GetItems() {
		if a.GetIsDefault() {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("default count = %d", defaults)
	}
	snapshot, err := s.GetAddressSnapshot(ctx, &user.AddressRef{UserId: uid, Id: firstID})
	if err != nil || snapshot.GetPhone() != testPhone || !snapshot.GetIsDefault() {
		t.Fatalf("snapshot = %v, %v", snapshot, err)
	}
	if _, err := s.DeleteAddress(ctx, &user.AddressRef{UserId: uid, Id: firstID}); err != nil {
		t.Fatal(err)
	}
	list, err = s.ListAddresses(ctx, &user.UserRef{UserId: uid})
	if err != nil || len(list.GetItems()) != 19 {
		t.Fatalf("删除后 list = %v, %v", len(list.GetItems()), err)
	}
}

func TestChangePasswordAndRefresh(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	code := sendCode(t, s, testPhone, "register")
	pwd := testPwd
	login, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, SmsCode: &code, Password: &pwd, Register: true})
	if err != nil {
		t.Fatal(err)
	}
	uid := login.GetProfile().GetId()
	// 从会话列表取 sid，用刷新令牌换一对新令牌。
	sess, err := s.ListSessions(ctx, &user.UserRef{UserId: uid})
	if err != nil || len(sess.GetItems()) != 1 {
		t.Fatalf("sessions = %v, %v", sess, err)
	}
	next, err := s.Refresh(ctx, &user.RefreshReq{RefreshToken: login.GetTokens().GetRefreshToken()})
	if err != nil || next.GetAccessToken() == "" {
		t.Fatalf("refresh = %v, %v", next, err)
	}
	if _, err := s.Refresh(ctx, &user.RefreshReq{RefreshToken: login.GetTokens().GetRefreshToken()}); !errs.Is(err, errs.Unauthenticated) {
		t.Fatalf("重放刷新令牌 err = %v", err)
	}
	newPwd := "voyacart456"
	if _, err := s.ChangePassword(ctx, &user.ChangePasswordReq{Session: &user.SessionRef{UserId: uid, Sid: sess.GetItems()[0].GetSid()}, OldPassword: pwd, NewPassword_: newPwd}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, Password: &pwd}); !hasCode(err, "CREDENTIALS_INVALID") {
		t.Fatalf("旧密码 err = %v", err)
	}
	if _, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, Password: &newPwd}); err != nil {
		t.Fatalf("新密码 err = %v", err)
	}
}

// 短信重置密码后：已有会话全部下线（刷新令牌也失效），登录失败计数与账号锁清除，新密码无需人机验证即可登录。
func TestResetPasswordRevokesSessionsAndClearsLock(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name, phone string
		wrong       int
	}{{"失败 3 次需人机验证", testPhone, 3}, {"失败 5 次已锁定", "13812345679", 5}} {
		t.Run(tc.name, func(t *testing.T) {
			code := sendCode(t, s, tc.phone, "register")
			pwd := testPwd
			login, err := s.Login(ctx, &user.LoginReq{Phone: tc.phone, SmsCode: &code, Password: &pwd, Register: true})
			if err != nil {
				t.Fatal(err)
			}
			uid := login.GetProfile().GetId()
			sess, err := s.ListSessions(ctx, &user.UserRef{UserId: uid})
			if err != nil || len(sess.GetItems()) != 1 {
				t.Fatalf("sessions = %v, %v", sess, err)
			}
			wrong := "wrong-password1"
			for i := 1; i <= tc.wrong; i++ {
				if _, err := s.Login(ctx, &user.LoginReq{Phone: tc.phone, Password: &wrong, CaptchaPassed: true}); !hasCode(err, "CREDENTIALS_INVALID") && !hasCode(err, "ACCOUNT_LOCKED") {
					t.Fatalf("第 %d 次错误密码 err = %v", i, err)
				}
			}
			reset, err := s.SendSmsCode(ctx, &user.SendSmsCodeReq{Phone: tc.phone, Scene: "reset", CaptchaPassed: true})
			if err != nil {
				t.Fatal(err)
			}
			newPwd := "voyacart789"
			if _, err := s.ResetPassword(ctx, &user.ResetPasswordReq{Phone: tc.phone, SmsCode: reset.GetDevCode(), NewPassword_: newPwd}); err != nil {
				t.Fatal(err)
			}
			if alive, err := s.sessions.Alive(ctx, uid, sess.GetItems()[0].GetSid()); err != nil || alive {
				t.Errorf("重置后旧会话仍有效: %v, %v", alive, err)
			}
			if _, err := s.Refresh(ctx, &user.RefreshReq{RefreshToken: login.GetTokens().GetRefreshToken()}); !errs.Is(err, errs.Unauthenticated) {
				t.Errorf("重置后旧刷新令牌 err = %v", err)
			}
			if _, err := s.Login(ctx, &user.LoginReq{Phone: tc.phone, Password: &newPwd}); err != nil {
				t.Errorf("重置后新密码登录 err = %v", err)
			}
		})
	}
}

func hasCode(err error, code string) bool {
	e, ok := errs.As(err)
	return ok && e.Code == code
}

func TestConcurrentAddressCreateRespectsLimit(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	code := sendCode(t, s, testPhone, "login")
	login, err := s.Login(ctx, &user.LoginReq{Phone: testPhone, SmsCode: &code})
	if err != nil {
		t.Fatal(err)
	}
	uid := login.GetProfile().GetId()
	var wg sync.WaitGroup
	for range 25 {
		wg.Go(func() {
			_, err := s.SaveAddress(ctx, &user.SaveAddressReq{UserId: uid, Receiver: "林知夏", Phone: &testPhone, Region: "上海市", Detail: "浦东新区世纪大道 1 号", IsDefault: true})
			if err != nil && !hasCode(err, "ADDRESS_LIMIT") {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	list, err := s.ListAddresses(ctx, &user.UserRef{UserId: uid})
	if err != nil {
		t.Fatal(err)
	}
	defaults := 0
	for _, a := range list.GetItems() {
		if a.GetIsDefault() {
			defaults++
		}
	}
	if len(list.GetItems()) != 20 || defaults != 1 {
		t.Fatalf("count=%d defaults=%d", len(list.GetItems()), defaults)
	}
}

func TestConcurrentSmsCodeRespectsResendWindow(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	var mu sync.Mutex
	sent, frequent := 0, 0
	for range 4 {
		wg.Go(func() {
			_, err := s.SendSmsCode(ctx, &user.SendSmsCodeReq{Phone: testPhone, Scene: "login"})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				sent++
			} else if hasCode(err, "SMS_TOO_FREQUENT") {
				frequent++
			} else {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if sent != 1 || frequent != 3 {
		t.Fatalf("sent=%d frequent=%d", sent, frequent)
	}
}
