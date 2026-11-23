package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

var phonePattern = regexp.MustCompile(`^1[0-9]{10}$`)
var captchaPattern = regexp.MustCompile(`^[0-9]{4}$`)
var captchaIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`)

const accessTTL = 15 * time.Minute

type shopOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

func shopOptions(p *merchant.StaffProfile) []shopOption {
	items := make([]shopOption, 0, len(p.GetShops()))
	for _, shop := range p.GetShops() {
		if shop.GetStatus() != "terminated" {
			items = append(items, shopOption{id(shop.GetShopId()), shop.GetName(), shop.GetRole()})
		}
	}
	return items
}

func (g *gateway) sign(who identity, role string) (map[string]any, error) {
	claims := auth.Claims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: id(who.staff)},
		Side:             auth.Merchant, SID: who.sid, Role: role,
	}
	if who.shop > 0 {
		claims.Shop = id(who.shop)
	}
	token, err := g.signer.Sign(claims, accessTTL)
	return map[string]any{"access_token": token, "expires_in": int(accessTTL.Seconds())}, err
}

func (g *gateway) captchaKey(captchaID string) string { return g.prefix + "captcha:" + captchaID }

func (g *gateway) captchaProof(captchaID, code string) string {
	return hex.EncodeToString(g.box.Digest("merchant.captcha:" + captchaID + ":" + code))
}

// 验证码渲染成 PNG；答案不会出现在响应、日志或 Redis 明文中。
func (g *gateway) captcha(ctx context.Context, c *app.RequestContext) {
	const digits = "0123456789"
	ent := randBytes(128)
	code := make([]byte, 4)
	for i := range code {
		code[i] = digits[ent[i]%10]
	}
	img := image.NewRGBA(image.Rect(0, 0, 112, 44))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{235, 241, 246, 255}), image.Point{}, draw.Src)
	segments := [...]image.Rectangle{
		image.Rect(3, 0, 15, 3), image.Rect(14, 2, 17, 15), image.Rect(14, 15, 17, 28),
		image.Rect(3, 27, 15, 30), image.Rect(1, 15, 4, 28), image.Rect(1, 2, 4, 15), image.Rect(3, 13, 15, 16),
	}
	masks := [...]uint8{63, 6, 91, 79, 102, 109, 125, 7, 127, 111}
	for i, digit := range code {
		offset := image.Pt(8+i*25+int(ent[i+4]%5), 5+int(ent[i+8]%6))
		ink := image.NewUniform(color.RGBA{ent[i+12] % 70, ent[i+16] % 80, 88, 255})
		for j, rect := range segments {
			if masks[digit-'0']&(1<<j) != 0 {
				draw.Draw(img, rect.Add(offset), ink, image.Point{}, draw.Src)
			}
		}
	}
	for i := 20; i < len(ent)-1; i++ {
		img.SetRGBA(int(ent[i])%112, int(ent[i+1])%44, color.RGBA{114, 136, 160, 255})
	}
	var pngBody bytes.Buffer
	if err := png.Encode(&pngBody, img); err != nil {
		g.fail(ctx, c, err)
		return
	}
	captchaID := randomID()
	if err := g.redis.Set(ctx, g.captchaKey(captchaID), g.captchaProof(captchaID, string(code)), 3*time.Minute).Err(); err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]string{"captcha_id": captchaID, "image": "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBody.Bytes())})
}

func (g *gateway) login(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Account     string `json:"account"`
		Password    string `json:"password"`
		CaptchaID   string `json:"captcha_id"`
		CaptchaCode string `json:"captcha_code"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	in.Account = strings.TrimSpace(in.Account)
	if !phonePattern.MatchString(in.Account) || in.Password == "" || len(in.Password) > 128 {
		g.fail(ctx, c, errs.Business("CREDENTIALS_INVALID", "账号或密码不正确"))
		return
	}
	if !captchaIDPattern.MatchString(in.CaptchaID) {
		g.fail(ctx, c, errs.Business("CAPTCHA_EXPIRED", "验证码已过期，请换一张"))
		return
	}
	proof, err := g.redis.GetDel(ctx, g.captchaKey(in.CaptchaID)).Result()
	switch {
	case errors.Is(err, redis.Nil):
		g.fail(ctx, c, errs.Business("CAPTCHA_EXPIRED", "验证码已过期，请换一张"))
		return
	case err != nil:
		g.fail(ctx, c, err)
		return
	}
	code := strings.TrimSpace(in.CaptchaCode)
	if !captchaPattern.MatchString(code) || proof != g.captchaProof(in.CaptchaID, code) {
		g.fail(ctx, c, errs.Business("CAPTCHA_INVALID", "验证码不正确，请换一张重新输入").With("fields", map[string]string{"captcha_code": "验证码不正确"}))
		return
	}
	profile, err := g.merchant.Login(ctx, &merchant.LoginReq{Phone: in.Account, Password: in.Password})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	sid, _, err := g.sessions.Create(ctx, profile.GetId(), "merchant-web", c.ClientIP())
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	session, err := g.sign(identity{staff: profile.GetId(), sid: sid}, "")
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, map[string]any{"session": session, "staff": map[string]string{"id": id(profile.GetId()), "name": profile.GetName()}, "shops": shopOptions(profile)})
}

func (g *gateway) activate(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Phone    string `json:"phone"`
		Code     string `json:"activation_code"`
		Password string `json:"password"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	if !phonePattern.MatchString(in.Phone) {
		g.fail(ctx, c, errs.InvalidField("phone", "请输入 11 位手机号"))
		return
	}
	if len(in.Password) < 8 || len(in.Password) > 128 {
		g.fail(ctx, c, errs.InvalidField("password", "密码须为 8 至 128 字节"))
		return
	}
	if in.Code == "" || len(in.Code) > 128 {
		g.fail(ctx, c, errs.Business("ACTIVATION_INVALID", "激活码不正确或已过期"))
		return
	}
	_, err := g.merchant.ActivateStaff(ctx, &merchant.ActivateStaffReq{Phone: in.Phone, Code: in.Code, Password: in.Password})
	g.respond(ctx, c, http.StatusNoContent, nil, err)
}

func (g *gateway) selectShop(ctx context.Context, c *app.RequestContext) {
	var in struct {
		ShopID string `json:"shop_id"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	shop, err := parseID("shop_id", in.ShopID)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	who := current(c)
	access, err := g.merchant.GetStaffAccess(ctx, &merchant.StaffShopReq{AccountId: who.staff, ShopId: shop})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	who.shop = shop
	session, err := g.sign(who, access.GetRole())
	g.respond(ctx, c, http.StatusOK, map[string]any{"session": session, "shop_id": id(shop), "role": access.GetRole()}, err)
}

func (g *gateway) logout(ctx context.Context, c *app.RequestContext) {
	who := current(c)
	_, err := g.sessions.Revoke(ctx, who.staff, who.sid)
	g.respond(ctx, c, http.StatusNoContent, nil, err)
}

func (g *gateway) meStaff(ctx context.Context, c *app.RequestContext) {
	who := current(c)
	p, err := g.merchant.GetStaff(ctx, &merchant.ByIdReq{Id: who.staff})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out := map[string]any{"id": id(p.GetId()), "name": p.GetName(), "shops": shopOptions(p)}
	if who.shop > 0 {
		out["current_shop_id"] = id(who.shop)
	}
	c.JSON(http.StatusOK, out)
}

func (g *gateway) me(ctx context.Context, c *app.RequestContext) {
	who := current(c)
	p, err := g.merchant.GetStaff(ctx, &merchant.ByIdReq{Id: who.staff})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	shop := who.access.GetShop()
	c.JSON(http.StatusOK, map[string]any{
		"staff": map[string]string{"id": id(who.staff), "name": who.access.GetStaffName(), "role": who.access.GetRole()},
		"shop":  map[string]string{"id": id(who.shop), "name": shop.GetName(), "wordmark": shop.GetWordmark(), "status": shop.GetStatus()},
		"shops": shopOptions(p), "permissions": who.access.GetPermissions(),
	})
}
