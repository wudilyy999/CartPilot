package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	merchant "github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// maxReturnAddresses 是每家店铺可保存的退货地址上限。
const maxReturnAddresses = 10

// textField 去掉首尾空白后要求 1..max 字，返回字段级错误。
func textField(fields map[string]string, field, value string, max int) string {
	v := strings.TrimSpace(value)
	if v == "" || utf8.RuneCountInString(v) > max {
		fields[field] = fmt.Sprintf("请填写 1–%d 字", max)
	}
	return v
}

func (s *Service) GetShopProfile(ctx context.Context, req *merchant.ByIdReq) (*merchant.ShopProfile, error) {
	p := merchant.ShopProfile{}
	var logo, pending string
	var opened time.Time
	err := s.db.QueryRowContext(ctx, `SELECT id, name, wordmark, intro, logo_key, pending_name, created_at FROM shop WHERE id=?`, req.GetId()).
		Scan(&p.Id, &p.Name, &p.Wordmark, &p.Intro, &logo, &pending, &opened)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询店铺资料: %w", err)
	}
	if logo != "" {
		p.LogoKey = &logo
	}
	if pending != "" {
		p.PendingName = &pending
	}
	p.OpenedAtMs = opened.UnixMilli()
	return &p, nil
}

// UpdateShopProfile 简介与 logo 立即生效；店铺名变化时写入待审核名称，平台审核通过后才替换。
func (s *Service) UpdateShopProfile(ctx context.Context, req *merchant.UpdateShopProfileReq) (*merchant.ShopProfile, error) {
	fields := map[string]string{}
	name := textField(fields, "name", req.GetName(), 30)
	intro := textField(fields, "intro", req.GetIntro(), 200)
	if len(fields) > 0 {
		return nil, errs.Invalid("店铺资料不完整").With("fields", fields)
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var current string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM shop WHERE id=? FOR UPDATE`, req.GetShopId()).Scan(&current); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			}
			return err
		}
		pending := ""
		if name != current {
			var taken int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM shop WHERE name=? AND id<>?`, name, req.GetShopId()).Scan(&taken); err != nil {
				return err
			}
			if taken > 0 {
				return errs.Business("SHOP_NAME_TAKEN", "店铺名称已被使用")
			}
			pending = name
		}
		_, err := tx.ExecContext(ctx, `UPDATE shop SET intro=?, logo_key=?, pending_name=?, updated_at=UTC_TIMESTAMP(3) WHERE id=?`,
			intro, req.GetLogoKey(), pending, req.GetShopId())
		return err
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("merchant: 修改店铺资料: %w", err)
	}
	return s.GetShopProfile(ctx, &merchant.ByIdReq{Id: req.GetShopId()})
}

func (s *Service) ListReturnAddresses(ctx context.Context, req *merchant.ByIdReq) (*merchant.ListReturnAddressesResp, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, receiver, phone, region, detail, is_default FROM return_address WHERE shop_id=? ORDER BY id`, req.GetId())
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询退货地址: %w", err)
	}
	defer rows.Close()
	items := []*merchant.ReturnAddress{}
	for rows.Next() {
		var a merchant.ReturnAddress
		if err := rows.Scan(&a.Id, &a.Receiver, &a.Phone, &a.Region, &a.Detail, &a.IsDefault); err != nil {
			return nil, err
		}
		items = append(items, &a)
	}
	return &merchant.ListReturnAddressesResp{Items: items}, rows.Err()
}

// SaveReturnAddress 新建或更新退货地址：第一个地址自动设为默认；设为默认时清除其他默认；更新时不能取消默认（改设其他地址为默认）。
func (s *Service) SaveReturnAddress(ctx context.Context, req *merchant.SaveReturnAddressReq) (*merchant.ReturnAddress, error) {
	fields := map[string]string{}
	a := merchant.ReturnAddress{
		Id:        req.GetId(),
		Receiver:  textField(fields, "receiver", req.GetReceiver(), 20),
		Phone:     textField(fields, "phone", req.GetPhone(), 20),
		Region:    textField(fields, "region", req.GetRegion(), 40),
		Detail:    textField(fields, "detail", req.GetDetail(), 80),
		IsDefault: req.GetIsDefault(),
	}
	if len(fields) > 0 {
		return nil, errs.Invalid("退货地址不完整").With("fields", fields)
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		// 锁店铺行串行化同店的地址写入，保证数量上限与唯一默认。
		var shopID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM shop WHERE id=? FOR UPDATE`, req.GetShopId()).Scan(&shopID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			}
			return err
		}
		if a.Id == 0 {
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM return_address WHERE shop_id=?`, shopID).Scan(&count); err != nil {
				return err
			}
			if count >= maxReturnAddresses {
				return errs.Business("LIMIT_REACHED", "最多保存 10 个退货地址")
			}
			a.IsDefault = a.IsDefault || count == 0
		} else {
			var wasDefault bool
			err := tx.QueryRowContext(ctx, `SELECT is_default FROM return_address WHERE id=? AND shop_id=?`, a.Id, shopID).Scan(&wasDefault)
			if errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			}
			if err != nil {
				return err
			}
			a.IsDefault = a.IsDefault || wasDefault
		}
		if a.IsDefault {
			if _, err := tx.ExecContext(ctx, `UPDATE return_address SET is_default=0, updated_at=UTC_TIMESTAMP(3) WHERE shop_id=? AND is_default=1`, shopID); err != nil {
				return err
			}
		}
		if a.Id != 0 {
			_, err := tx.ExecContext(ctx, `UPDATE return_address SET receiver=?, phone=?, region=?, detail=?, is_default=?, updated_at=UTC_TIMESTAMP(3)
WHERE id=? AND shop_id=?`, a.Receiver, a.Phone, a.Region, a.Detail, a.IsDefault, a.Id, shopID)
			return err
		}
		id, err := s.ids.Next()
		if err != nil {
			return err
		}
		a.Id = id
		_, err = tx.ExecContext(ctx, `INSERT INTO return_address (id, shop_id, receiver, phone, region, detail, is_default, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`, a.Id, shopID, a.Receiver, a.Phone, a.Region, a.Detail, a.IsDefault)
		return err
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("merchant: 保存退货地址: %w", err)
	}
	return &a, nil
}

// DeleteReturnAddress 删除退货地址；默认地址不能删除。
func (s *Service) DeleteReturnAddress(ctx context.Context, req *merchant.ShopItemReq) (*merchant.Empty, error) {
	var isDefault bool
	err := s.db.QueryRowContext(ctx, `SELECT is_default FROM return_address WHERE id=? AND shop_id=?`, req.GetId(), req.GetShopId()).Scan(&isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询退货地址: %w", err)
	}
	if isDefault {
		return nil, errs.Business("DEFAULT_ADDRESS", "默认退货地址不能删除，请先把其他地址设为默认")
	}
	// 条件删除：并发设为默认时不删除。
	res, err := s.db.ExecContext(ctx, `DELETE FROM return_address WHERE id=? AND shop_id=? AND is_default=0`, req.GetId(), req.GetShopId())
	n, err := store.Affected(res, err)
	if err != nil {
		return nil, fmt.Errorf("merchant: 删除退货地址: %w", err)
	}
	if n == 0 {
		return nil, errs.Conflict("default")
	}
	return &merchant.Empty{}, nil
}

func (s *Service) ListShippingTemplates(ctx context.Context, req *merchant.ByIdReq) (*merchant.ListShippingTemplatesResp, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, shop_id, name, charge_by, rules, free_threshold_cents, excluded_regions
FROM shipping_template WHERE shop_id=? ORDER BY created_at, id`, req.GetId())
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询运费模板: %w", err)
	}
	defer rows.Close()
	items := []*merchant.ShippingTemplate{}
	for rows.Next() {
		t := merchant.ShippingTemplate{Input: &merchant.ShippingTemplateInput{}}
		var name string
		if err := rows.Scan(&t.Id, &t.Input.ShopId, &name, &t.Input.ChargeBy, &t.Input.Rules, &t.Input.FreeThresholdCents, &t.Input.ExcludedRegions); err != nil {
			return nil, err
		}
		t.Input.Name = &name
		items = append(items, &t)
	}
	return &merchant.ListShippingTemplatesResp{Items: items}, rows.Err()
}

// DeleteShippingTemplate 按店铺归属删除。网关先调用 product RetireShippingTemplate：模板仍被商品引用时那里返回 TEMPLATE_IN_USE，
// 退役成功后商品不能再引用它，网关再调用本方法删除；本方法失败时重试即可，退役可重复调用。
func (s *Service) DeleteShippingTemplate(ctx context.Context, req *merchant.ShopItemReq) (*merchant.Empty, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM shipping_template WHERE id=? AND shop_id=?`, req.GetId(), req.GetShopId())
	n, err := store.Affected(res, err)
	if err != nil {
		return nil, fmt.Errorf("merchant: 删除运费模板: %w", err)
	}
	if n == 0 {
		return nil, errs.NotFound
	}
	return &merchant.Empty{}, nil
}
