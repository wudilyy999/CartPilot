package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

type addressRow struct {
	id          int64
	receiver    string
	phone       string
	phoneMasked string
	region      string
	detail      string
	isDefault   bool
}

func (s *Service) scanAddress(rows *sql.Rows) (*addressRow, error) {
	var a addressRow
	var receiver, phone, detail []byte
	var def int
	if err := rows.Scan(&a.id, &receiver, &phone, &a.phoneMasked, &a.region, &detail, &def); err != nil {
		return nil, err
	}
	var err error
	if a.receiver, err = s.box.Open(receiver, "user.address.receiver"); err != nil {
		return nil, fmt.Errorf("user: 解密收货人: %w", err)
	}
	if a.phone, err = s.box.Open(phone, "user.address.phone"); err != nil {
		return nil, fmt.Errorf("user: 解密地址手机号: %w", err)
	}
	if a.detail, err = s.box.Open(detail, "user.address.detail"); err != nil {
		return nil, fmt.Errorf("user: 解密详细地址: %w", err)
	}
	a.isDefault = def != 0
	return &a, nil
}

const addressColumns = `id, receiver_cipher, phone_cipher, phone_masked, region, detail_cipher, is_default`

func (s *Service) address(ctx context.Context, id, uid int64) (*addressRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+addressColumns+` FROM user_address WHERE id=? AND user_id=? AND deleted_at IS NULL`, id, uid)
	if err != nil {
		return nil, fmt.Errorf("user: 查询地址: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	a, err := s.scanAddress(rows)
	if err != nil {
		return nil, err
	}
	return a, rows.Err()
}

func toAddress(a *addressRow) *user.Address {
	return &user.Address{Id: a.id, Receiver: a.receiver, PhoneMasked: a.phoneMasked, Region: a.region, Detail: a.detail, IsDefault: a.isDefault}
}

func checkAddress(receiver, phone, region, detail string, phoneRequired bool) *errs.Error {
	fields := map[string]string{}
	receiver, region, detail = strings.TrimSpace(receiver), strings.TrimSpace(region), strings.TrimSpace(detail)
	if receiver == "" || len([]rune(receiver)) > 20 {
		fields["receiver"] = "请填写 1–20 字的收货人"
	}
	if (phoneRequired || phone != "") && !phonePattern.MatchString(phone) {
		fields["phone"] = "请填写 11 位手机号"
	}
	if region == "" {
		fields["region"] = "请选择所在地区"
	}
	runes := len([]rune(detail))
	if detail == "" || runes < 4 || runes > 120 {
		fields["detail"] = "详细地址需 4–120 字"
	}
	if len(fields) > 0 {
		return errs.Invalid("请检查地址信息").With("fields", fields)
	}
	return nil
}

func (s *Service) ListAddresses(ctx context.Context, req *user.UserRef) (*user.ListAddressesResp, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+addressColumns+` FROM user_address WHERE user_id=? AND deleted_at IS NULL ORDER BY id`, req.GetUserId())
	if err != nil {
		return nil, fmt.Errorf("user: 查询地址列表: %w", err)
	}
	defer rows.Close()
	out := []*user.Address{}
	for rows.Next() {
		a, err := s.scanAddress(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, toAddress(a))
	}
	return &user.ListAddressesResp{Items: out}, rows.Err()
}

func (s *Service) SaveAddress(ctx context.Context, req *user.SaveAddressReq) (*user.Address, error) {
	receiver, region, detail := strings.TrimSpace(req.GetReceiver()), strings.TrimSpace(req.GetRegion()), strings.TrimSpace(req.GetDetail())
	if e := checkAddress(receiver, req.GetPhone(), region, detail, req.GetId() == 0); e != nil {
		return nil, e
	}
	uid := req.GetUserId()
	var a *addressRow
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := lockUser(ctx, tx, uid); err != nil {
			return err
		}
		if req.GetId() == 0 {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_address WHERE user_id=? AND deleted_at IS NULL`, uid).Scan(&n); err != nil {
				return fmt.Errorf("user: 统计地址: %w", err)
			}
			if n >= s.cfg.MaxAddresses {
				return errs.Business("ADDRESS_LIMIT", "最多保存 20 个地址")
			}
			id, err := s.ids.Next()
			if err != nil {
				return err
			}
			phone := req.GetPhone()
			now := time.Now().UTC()
			_, err = tx.ExecContext(ctx, `INSERT INTO user_address
(id, user_id, receiver_cipher, phone_cipher, phone_masked, region, detail_cipher, is_default, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, uid,
				s.box.Seal(receiver, "user.address.receiver"), s.box.Seal(phone, "user.address.phone"), pii.MaskPhone(phone),
				region, s.box.Seal(detail, "user.address.detail"), req.GetIsDefault() || n == 0, now, now)
			if err != nil {
				return fmt.Errorf("user: 新增地址: %w", err)
			}
			a = &addressRow{id: id, receiver: receiver, phone: phone, phoneMasked: pii.MaskPhone(phone), region: region, detail: detail, isDefault: req.GetIsDefault() || n == 0}
		} else {
			var err error
			a, err = s.addressInTx(ctx, tx, req.GetId(), uid)
			if err != nil {
				return err
			}
			if a == nil {
				return errs.NotFound
			}
			if req.GetPhone() != "" {
				a.phone = req.GetPhone()
				a.phoneMasked = pii.MaskPhone(a.phone)
			}
			a.receiver, a.region, a.detail = receiver, region, detail
			if req.GetIsDefault() {
				a.isDefault = true
			}
			_, err = tx.ExecContext(ctx, `UPDATE user_address SET receiver_cipher=?, phone_cipher=?, phone_masked=?, region=?, detail_cipher=?, is_default=?, updated_at=UTC_TIMESTAMP(3) WHERE id=?`,
				s.box.Seal(receiver, "user.address.receiver"), s.box.Seal(a.phone, "user.address.phone"), a.phoneMasked,
				region, s.box.Seal(detail, "user.address.detail"), a.isDefault, a.id)
			if err != nil {
				return fmt.Errorf("user: 修改地址: %w", err)
			}
		}
		if a.isDefault {
			if _, err := tx.ExecContext(ctx, `UPDATE user_address SET is_default=0 WHERE user_id=? AND id<>? AND deleted_at IS NULL`, uid, a.id); err != nil {
				return fmt.Errorf("user: 取消其他默认地址: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return toAddress(a), nil
}

func (s *Service) addressInTx(ctx context.Context, tx *sql.Tx, id, uid int64) (*addressRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+addressColumns+` FROM user_address WHERE id=? AND user_id=? AND deleted_at IS NULL`, id, uid)
	if err != nil {
		return nil, fmt.Errorf("user: 查询地址: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	return s.scanAddress(rows)
}

func (s *Service) DeleteAddress(ctx context.Context, req *user.AddressRef) (*user.Empty, error) {
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := lockUser(ctx, tx, req.GetUserId()); err != nil {
			return err
		}
		a, err := s.addressInTx(ctx, tx, req.GetId(), req.GetUserId())
		if err != nil {
			return err
		}
		if a == nil {
			return errs.NotFound
		}
		if _, err := tx.ExecContext(ctx, `UPDATE user_address SET deleted_at=UTC_TIMESTAMP(3) WHERE id=?`, a.id); err != nil {
			return fmt.Errorf("user: 删除地址: %w", err)
		}
		if a.isDefault {
			var next int64
			if err := tx.QueryRowContext(ctx, `SELECT id FROM user_address WHERE user_id=? AND deleted_at IS NULL ORDER BY id LIMIT 1`, req.GetUserId()).Scan(&next); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("user: 查询新默认地址: %w", err)
			} else if err == nil {
				if _, err := tx.ExecContext(ctx, `UPDATE user_address SET is_default=1 WHERE id=?`, next); err != nil {
					return fmt.Errorf("user: 重新设置默认地址: %w", err)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &user.Empty{}, nil
}

func (s *Service) GetAddressSnapshot(ctx context.Context, req *user.AddressRef) (*user.AddressSnapshot, error) {
	a, err := s.address(ctx, req.GetId(), req.GetUserId())
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errs.NotFound
	}
	return &user.AddressSnapshot{Id: a.id, Receiver: a.receiver, Phone: a.phone, Region: a.region, Detail: a.detail, IsDefault: &a.isDefault}, nil
}

// lockUser 锁住用户行，使同一用户的地址写入串行（避免并发下两个默认或突破上限）。
func lockUser(ctx context.Context, tx *sql.Tx, uid int64) error {
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM user WHERE id=? FOR UPDATE`, uid).Scan(&id); err != nil {
		return fmt.Errorf("user: 锁定用户: %w", err)
	}
	return nil
}
