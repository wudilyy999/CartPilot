package service

import (
	"context"
	"testing"
	"time"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

type profilesFake map[int64]time.Time

func (p profilesFake) GetProfile(_ context.Context, req *user.UserRef) (*user.Profile, error) {
	since, ok := p[req.GetUserId()]
	if !ok {
		return nil, errs.NotFound
	}
	return &user.Profile{Id: req.GetUserId(), MemberSinceMs: since.UnixMilli()}, nil
}

// 风控：黑名单（用户 / 设备 / IP）、注册不满 24 小时、同设备超过 3 个账号、同 IP 超过 10 个账号；同一账号重复取资格不占名额。
func TestFlashRisk(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	ctx := context.Background()
	old := time.Now().Add(-48 * time.Hour)
	profiles := profilesFake{100: time.Now().Add(-time.Hour)}
	for uid := int64(1); uid <= 20; uid++ {
		profiles[uid] = old
	}
	r := NewFlashRisk(rdb, prefix, profiles)
	req := func(uid int64, device, ip string) *marketing.FlashTokenReq {
		return &marketing.FlashTokenReq{ActivitySkuId: 1, UserId: uid, AddressId: 1, DeviceId: device, Ip: ip}
	}
	for range 2 {
		if err := r.Check(ctx, req(1, "d1", "10.0.0.1")); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Check(ctx, req(100, "d100", "10.0.0.100")); !errs.Is(err, errFlashNewAccount) {
		t.Fatalf("新账号 = %v", err)
	}
	for kind, value := range map[string]string{"user": "2", "device": "bad-device", "ip": "10.6.6.6"} {
		if err := rdb.SAdd(ctx, prefix+"risk:block:"+kind, value).Err(); err != nil {
			t.Fatal(err)
		}
	}
	for name, r2 := range map[string]*marketing.FlashTokenReq{"用户": req(2, "d2", "10.0.0.2"), "设备": req(3, "bad-device", "10.0.0.3"), "IP": req(4, "d4", "10.6.6.6")} {
		if err := r.Check(ctx, r2); !errs.Is(err, errFlashBlocked) {
			t.Fatalf("黑名单%s = %v", name, err)
		}
	}
	// 同一设备：账号 1 已登记，再加 5、6 共 3 个；第 4 个账号被拒，已登记的账号仍可取资格。
	for _, uid := range []int64{5, 6} {
		if err := r.Check(ctx, req(uid, "d1", "10.0.1.1")); err != nil {
			t.Fatalf("同设备第 %d 个账号: %v", uid, err)
		}
	}
	if err := r.Check(ctx, req(7, "d1", "10.0.1.1")); !errs.Is(err, errFlashCrowded) {
		t.Fatalf("同设备第 4 个账号 = %v", err)
	}
	if err := r.Check(ctx, req(5, "d1", "10.0.1.1")); err != nil {
		t.Fatalf("已登记账号 = %v", err)
	}
	if ttl := rdb.PTTL(ctx, prefix+"risk:fs:device:d1").Val(); ttl <= 0 || ttl > time.Hour {
		t.Fatalf("设备窗口 = %v", ttl)
	}
	// 同一 IP：10.0.2.1 上 10 个账号（各自不同设备）后第 11 个被拒。
	for uid := int64(8); uid <= 17; uid++ {
		if err := r.Check(ctx, req(uid, "ip-d"+string(rune('a'+uid)), "10.0.2.1")); err != nil {
			t.Fatalf("同 IP 第 %d 个账号: %v", uid-7, err)
		}
	}
	if err := r.Check(ctx, req(18, "ip-dz", "10.0.2.1")); !errs.Is(err, errFlashCrowded) {
		t.Fatalf("同 IP 第 11 个账号 = %v", err)
	}
	if err := r.Check(ctx, req(999, "d999", "10.0.9.9")); !errs.Is(err, errs.NotFound) {
		t.Fatalf("账号不存在 = %v", err)
	}
}
