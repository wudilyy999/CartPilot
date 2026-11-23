package main

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// captchaPassed 用配置的校验器检查人机验证凭证；未携带凭证视为未通过，不调用校验服务。
func (a *appState) captchaPassed(ctx context.Context, c *app.RequestContext, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	return a.captcha.Verify(ctx, token, ipOf(c))
}

// B-AUTH-01 发送短信验证码。captcha_token 由配置的人机验证校验器判定。
func (a *appState) sendSMSCode(ctx context.Context, c *app.RequestContext) {
	var in smsCodeInput
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	if !validPhone(in.Phone) || (in.Scene != "login" && in.Scene != "register" && in.Scene != "reset" && in.Scene != "bind") {
		a.fail(ctx, c, errs.Invalid("手机号或 scene 不合法"))
		return
	}
	if !a.publicLimit(ctx, c, "sms", time.Hour, 10) {
		return
	}
	passed, err := a.captchaPassed(ctx, c, in.CaptchaToken)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	resp, err := a.users.SendSmsCode(ctx, &user.SendSmsCodeReq{
		Phone: in.Phone, Scene: in.Scene, CaptchaPassed: passed, Ip: ipOf(c),
	})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, map[string]any{
		"sent": true, "expires_in": resp.GetExpiresIn(), "resend_after": resp.GetResendAfter(), "dev_code": resp.GetDevCode(),
	})
}

// B-AUTH-02 登录（短信或密码），短信且账号不存在时自动注册。
func (a *appState) login(ctx context.Context, c *app.RequestContext) {
	var in loginInput
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	if !validPhone(in.Phone) || (in.SMSCode == "" && in.Password == "") {
		a.fail(ctx, c, errs.Invalid("请输入验证码或密码"))
		return
	}
	if !a.publicLimit(ctx, c, "login", time.Hour, 20) {
		return
	}
	passed, err := a.captchaPassed(ctx, c, in.CaptchaToken)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	resp, err := a.users.Login(ctx, &user.LoginReq{
		Phone: in.Phone, Password: optional(in.Password), SmsCode: optional(in.SMSCode),
		Register: in.Scene == "register", CaptchaPassed: passed,
		Device: in.DeviceName, Ip: ipOf(c),
	})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	tokens := toTokenPair(resp.GetTokens())
	c.JSON(http.StatusCreated, map[string]any{
		"access_token": tokens.AccessToken, "refresh_token": tokens.RefreshToken, "expires_in": tokens.ExpiresIn,
		"user": toProfile(resp.GetProfile()),
	})
}

// B-AUTH 重置密码。
func (a *appState) resetPassword(ctx context.Context, c *app.RequestContext) {
	var in resetInput
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	if !validPhone(in.Phone) || in.SMSCode == "" {
		a.fail(ctx, c, errs.InvalidField("sms_code", "必填"))
		return
	}
	if !a.publicLimit(ctx, c, "reset", time.Hour, 10) {
		return
	}
	if _, err := a.users.ResetPassword(ctx, &user.ResetPasswordReq{Phone: in.Phone, SmsCode: in.SMSCode, NewPassword_: in.NewPassword}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// B-AUTH-03 刷新访问令牌。
func (a *appState) refresh(ctx context.Context, c *app.RequestContext) {
	var in refreshInput
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	if in.RefreshToken == "" {
		a.fail(ctx, c, errs.Unauthenticated)
		return
	}
	tokens, err := a.users.Refresh(ctx, &user.RefreshReq{RefreshToken: in.RefreshToken})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toTokenPair(tokens))
}

// B-AUTH-04 退出当前会话。
func (a *appState) logout(ctx context.Context, c *app.RequestContext) {
	id := current(c)
	if _, err := a.users.Logout(ctx, &user.SessionRef{UserId: id.uid, Sid: id.sid}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// B-AUTH-05 修改密码，服务下线其他设备。
func (a *appState) changePassword(ctx context.Context, c *app.RequestContext) {
	var in passwordInput
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	id := current(c)
	_, err := a.users.ChangePassword(ctx, &user.ChangePasswordReq{
		Session: &user.SessionRef{UserId: id.uid, Sid: id.sid}, OldPassword: in.OldPassword, NewPassword_: in.NewPassword,
	})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"signed_out_devices": true})
}

// B-AUTH-06 修改绑定手机号。
func (a *appState) changePhone(ctx context.Context, c *app.RequestContext) {
	var in phoneInput
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	if !validPhone(in.Phone) || in.SMSCode == "" {
		a.fail(ctx, c, errs.InvalidField("sms_code", "必填"))
		return
	}
	p, err := a.users.ChangePhone(ctx, &user.ChangePhoneReq{UserId: current(c).uid, Phone: in.Phone, SmsCode: in.SMSCode})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toProfile(p))
}

// B-AUTH-06 登录设备列表，当前会话由网关本地标识。
func (a *appState) listSessions(ctx context.Context, c *app.RequestContext) {
	id := current(c)
	resp, err := a.users.ListSessions(ctx, &user.UserRef{UserId: id.uid})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]sessionView, 0, len(resp.GetItems()))
	for _, s := range resp.GetItems() {
		items = append(items, sessionView{
			ID: s.GetSid(), Device: s.GetDevice(), Location: s.GetIp(),
			LastActiveAt: s.GetActiveMs(), Current: s.GetSid() == id.sid,
		})
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}

// B-AUTH-07 下线指定设备。
func (a *appState) revokeSession(ctx context.Context, c *app.RequestContext) {
	sid := c.Param("sid")
	if _, err := a.users.RevokeSession(ctx, &user.SessionRef{UserId: current(c).uid, Sid: sid}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// B-ADDR-01 地址列表。
func (a *appState) listAddresses(ctx context.Context, c *app.RequestContext) {
	resp, err := a.users.ListAddresses(ctx, &user.UserRef{UserId: current(c).uid})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]addressView, 0, len(resp.GetItems()))
	for _, row := range resp.GetItems() {
		items = append(items, toAddress(row))
	}
	c.JSON(http.StatusOK, map[string]any{"items": items, "limit": 20})
}

// B-ADDR-02 新增地址。
func (a *appState) saveAddress(ctx context.Context, c *app.RequestContext) {
	var in addressInput
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	if fields := checkAddress(in, true); len(fields) > 0 {
		a.fail(ctx, c, errs.Invalid("请检查地址信息").With("fields", fields))
		return
	}
	row, err := a.users.SaveAddress(ctx, &user.SaveAddressReq{
		UserId: current(c).uid, Receiver: in.Receiver, Phone: optional(in.Phone), Region: in.Region, Detail: in.Detail, IsDefault: in.IsDefault,
	})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, toAddress(row))
}

// B-ADDR-03 修改地址。
func (a *appState) updateAddress(ctx context.Context, c *app.RequestContext) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		a.fail(ctx, c, errs.NotFound)
		return
	}
	var in addressInput
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	if fields := checkAddress(in, false); len(fields) > 0 {
		a.fail(ctx, c, errs.Invalid("请检查地址信息").With("fields", fields))
		return
	}
	row, err := a.users.SaveAddress(ctx, &user.SaveAddressReq{
		UserId: current(c).uid, Id: &id, Receiver: in.Receiver, Phone: optional(in.Phone), Region: in.Region, Detail: in.Detail, IsDefault: in.IsDefault,
	})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toAddress(row))
}

// B-ADDR-04 删除地址。
func (a *appState) deleteAddress(ctx context.Context, c *app.RequestContext) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		a.fail(ctx, c, errs.NotFound)
		return
	}
	if _, err := a.users.DeleteAddress(ctx, &user.AddressRef{UserId: current(c).uid, Id: id}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func validPhone(phone string) bool {
	if len(phone) != 11 || phone[0] != '1' {
		return false
	}
	for _, ch := range phone[1:] {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func checkAddress(in addressInput, phoneRequired bool) map[string]string {
	fields := make(map[string]string)
	receiver, detail := trim(in.Receiver), trim(in.Detail)
	if receiver == "" || len([]rune(receiver)) > 20 {
		fields["receiver"] = "请填写 1–20 字的收货人"
	}
	if (phoneRequired || in.Phone != "") && !validPhone(in.Phone) {
		fields["phone"] = "请填写 11 位手机号"
	}
	if trim(in.Region) == "" {
		fields["region"] = "请选择所在地区"
	}
	n := len([]rune(detail))
	if n < 4 || n > 120 {
		fields["detail"] = "详细地址需 4–120 字"
	}
	return fields
}

func trim(s string) string {
	i, j := 0, len(s)
	for i < j && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	for j > i && (s[j-1] == ' ' || s[j-1] == '\t' || s[j-1] == '\n' || s[j-1] == '\r') {
		j--
	}
	return s[i:j]
}
