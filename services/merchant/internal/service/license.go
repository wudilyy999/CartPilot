package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/google/uuid"
	_ "golang.org/x/image/webp"
)

const maxLicenseSize = 5 << 20
const maxLicensePixels = 16_000_000

var licenseResubmitRequired = errs.Business("LICENSE_RESUBMIT_REQUIRED", "资质不完整或无法读取，请重新上传本账号的原始执照图片后提交").
	With("fields", map[string]string{"license_images": "请重新上传本账号可正常预览的原始执照图片"})

func validLicenseKey(key string) bool {
	id, err := uuid.Parse(key)
	return err == nil && id.String() == key
}

func validLicenseKeys(keys []string) bool {
	if len(keys) < 1 || len(keys) > 9 {
		return false
	}
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if !validLicenseKey(key) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// 先限制解码像素数，再读完整图像，避免只有文件头的损坏图片进入审核。
func validLicenseImage(content []byte, mime string) bool {
	if len(content) == 0 || len(content) > maxLicenseSize ||
		(mime != "image/jpeg" && mime != "image/png" && mime != "image/webp") || http.DetectContentType(content) != mime {
		return false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil || config.Height <= 0 || config.Width <= 0 || config.Width > maxLicensePixels/config.Height {
		return false
	}
	_, _, err = image.Decode(bytes.NewReader(content))
	return err == nil
}

func checkApplicationLicenses(ctx context.Context, q store.Querier, staff int64, keys []string) error {
	if !validLicenseKeys(keys) {
		return licenseResubmitRequired
	}
	for _, key := range keys {
		image, err := readLicense(q.QueryRowContext(ctx, `SELECT content_type, content FROM license_image WHERE staff_id=? AND object_key=?`, staff, key))
		if errs.Is(err, errs.NotFound) {
			return licenseResubmitRequired
		}
		if err != nil {
			return err
		}
		if !validLicenseImage(image.Content, image.ContentType) {
			return licenseResubmitRequired
		}
	}
	return nil
}

func (s *Service) UploadLicense(ctx context.Context, in *merchant.LicenseUpload) (string, error) {
	content, mime := in.GetContent(), in.GetContentType()
	if len(content) == 0 || len(content) > maxLicenseSize {
		return "", errs.InvalidField("license_images", "请上传不超过 5 MB 的图片")
	}
	if !validLicenseImage(content, mime) {
		return "", errs.InvalidField("license_images", "请上传可正常打开的 JPG、PNG 或 WebP 图片，最多 1600 万像素")
	}
	key := uuid.NewString()
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var staff int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM merchant_account WHERE id=? FOR UPDATE`, in.GetApplicantStaffId()).Scan(&staff); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM license_image WHERE staff_id=? AND created_at<UTC_TIMESTAMP(3)-INTERVAL 7 DAY
AND NOT EXISTS (SELECT 1 FROM merchant_application a WHERE a.applicant_staff_id=license_image.staff_id AND JSON_CONTAINS(a.license_images,JSON_QUOTE(license_image.object_key)))`, staff); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM license_image WHERE staff_id=?`, staff).Scan(&count); err != nil {
			return err
		}
		if count >= 24 {
			return errs.Business("LICENSE_LIMIT_REACHED", "资质上传数量已达到上限，请使用已保存的文件")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO license_image (object_key, staff_id, content_type, content) VALUES (?,?,?,?)`, key, staff, mime, content)
		return err
	})
	return key, err
}

func (s *Service) GetStaffLicense(ctx context.Context, in *merchant.LicenseForStaff) (*merchant.LicenseImage, error) {
	if !validLicenseKey(in.GetKey()) {
		return nil, errs.NotFound
	}
	return readLicense(s.db.QueryRowContext(ctx, `SELECT content_type,content FROM license_image WHERE staff_id=? AND object_key=?`,
		in.GetApplicantStaffId(), in.GetKey()))
}

func (s *Service) GetApplicationLicense(ctx context.Context, in *merchant.LicenseForApplication) (*merchant.LicenseImage, error) {
	if !validLicenseKey(in.GetKey()) {
		return nil, errs.NotFound
	}
	image, err := readLicense(s.db.QueryRowContext(ctx, `SELECT COALESCE(l.content_type,''), l.content
FROM merchant_application a LEFT JOIN license_image l ON l.staff_id=a.applicant_staff_id AND l.object_key=?
WHERE a.id=? AND a.version=? AND a.status='pending_review' AND a.submitted_at IS NOT NULL
AND JSON_CONTAINS(a.license_images, JSON_QUOTE(?))`,
		in.GetKey(), in.GetApplicationId(), in.GetVersion(), in.GetKey()))
	if err != nil {
		return nil, err
	}
	if !validLicenseImage(image.Content, image.ContentType) {
		return nil, licenseResubmitRequired
	}
	return image, nil
}

func readLicense(row *sql.Row) (*merchant.LicenseImage, error) {
	out := &merchant.LicenseImage{}
	err := row.Scan(&out.ContentType, &out.Content)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	return out, err
}
