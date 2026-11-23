package service

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestLicenseVisibilityAndSubmission(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	owner, err := f.s.CreateStaffAccount(ctx, &merchant.CreateStaffAccountReq{Phone: "13900003001", Password: "fixture-pass-1"})
	if err != nil {
		t.Fatal(err)
	}
	var pngImage bytes.Buffer
	if err := png.Encode(&pngImage, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UploadLicense(ctx, &merchant.LicenseUpload{ApplicantStaffId: owner, ContentType: "image/jpeg", Content: pngImage.Bytes()}); err == nil {
		t.Fatal("应拒绝与声明格式不符的图片")
	}
	if _, err := f.s.UploadLicense(ctx, &merchant.LicenseUpload{ApplicantStaffId: owner, ContentType: "image/png", Content: pngImage.Bytes()[:24]}); err == nil {
		t.Fatal("通过文件头识别的截断图片也必须拒绝")
	}
	key, err := f.s.UploadLicense(ctx, &merchant.LicenseUpload{ApplicantStaffId: owner, ContentType: "image/png", Content: pngImage.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.GetStaffLicense(ctx, &merchant.LicenseForStaff{ApplicantStaffId: owner + 1, Key: key}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("其他账号可以读取资质: %v", err)
	}
	in := appInput(owner, "LICENSE_TEST")
	in.LicenseImages = []string{key}
	draft, err := f.s.CreateApplication(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	view := &merchant.LicenseForApplication{ApplicationId: draft.GetId(), Key: key, Version: draft.GetVersion()}
	if _, err := f.s.GetApplicationLicense(ctx, view); !errs.Is(err, errs.NotFound) {
		t.Fatalf("运营无法读到未提交的草稿: %v", err)
	}
	submitted, err := f.s.SubmitApplication(ctx, &merchant.SubmitApplicationReq{Id: draft.GetId(), Version: draft.GetVersion(), ApplicantStaffId: owner})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.GetApplicationLicense(ctx, view); !errs.Is(err, errs.NotFound) {
		t.Fatalf("旧版本不应读到当前资质: %v", err)
	}
	view.Version = submitted.GetVersion()
	got, err := f.s.GetApplicationLicense(ctx, view)
	if err != nil || got.GetContentType() != "image/png" || !bytes.Equal(got.GetContent(), pngImage.Bytes()) {
		t.Fatalf("实际提交的资质不可核对: %v", err)
	}
	rejected, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: draft.Id, Version: submitted.Version, RejectReason: ptr("重新上传")})
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []int32{submitted.Version, rejected.Version} {
		view.Version = version
		if _, err := f.s.GetApplicationLicense(ctx, view); !errs.Is(err, errs.NotFound) {
			t.Fatalf("驳回后版本 %d 仍可预览: %v", version, err)
		}
	}
	key2, err := f.s.UploadLicense(ctx, &merchant.LicenseUpload{ApplicantStaffId: owner, ContentType: "image/png", Content: pngImage.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	in.EntityName, in.LicenseImages = "新草稿主体", []string{key2}
	saved, err := f.s.SaveApplication(ctx, &merchant.SaveApplicationReq{Id: draft.Id, Version: rejected.Version, Input: in})
	if err != nil || saved.GetStatus() != "draft" || saved.SubmittedAtMs != nil || saved.GetRejectReason() == "" {
		t.Fatalf("驳回后编辑必须变成独立于运营的草稿: %v", err)
	}
	if _, err := f.s.GetOpsApplication(ctx, &merchant.ByIdReq{Id: draft.Id}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("草稿详情泄露: %v", err)
	}
	page, err := f.s.ListOpsApplications(ctx, &merchant.OpsPageReq{Page: 1, PageSize: 10})
	if err != nil || page.GetTotal() != 0 {
		t.Fatalf("草稿出现在运营队列: %v", err)
	}
	view.Version, view.Key = saved.Version, key2
	if _, err := f.s.GetApplicationLicense(ctx, view); !errs.Is(err, errs.NotFound) {
		t.Fatalf("新上传未提交的资质泄露: %v", err)
	}
	resubmitted, err := f.s.SubmitApplication(ctx, &merchant.SubmitApplicationReq{Id: draft.Id, Version: saved.Version, ApplicantStaffId: owner})
	if err != nil {
		t.Fatal(err)
	}
	view.Version = resubmitted.Version
	if _, err := f.s.GetApplicationLicense(ctx, view); err != nil {
		t.Fatalf("重提的新版本不能读: %v", err)
	}
	view.Key = key
	if _, err := f.s.GetApplicationLicense(ctx, view); !errs.Is(err, errs.NotFound) {
		t.Fatalf("旧资质没有被新版本授权: %v", err)
	}
	if _, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: draft.Id, Version: submitted.Version, Approve: true}); !errs.Is(err, errs.VersionMismatch) {
		t.Fatalf("已查看的旧版本不得通过: %v", err)
	}
	approved, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: draft.Id, Version: resubmitted.Version, Approve: true})
	if err != nil || approved.GetShopId() == 0 {
		t.Fatalf("预览可读且归属正确的版本不能通过: %v", err)
	}
	view.Version, view.Key = approved.Version, key2
	if _, err := f.s.GetApplicationLicense(ctx, view); !errs.Is(err, errs.NotFound) {
		t.Fatalf("审阅结束后不应继续授权资质预览: %v", err)
	}
}

func TestApprovalRejectsLegacyMissingForeignAndTruncatedLicenses(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	in := appInput(91, "LEGACY-LICENSE")
	draft, err := f.s.CreateApplication(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	current, err := submit(ctx, f, draft)
	if err != nil {
		t.Fatal(err)
	}
	own := in.LicenseImages[0]
	missing := "afacc42f-2696-4f8b-8640-0fb29479e939"
	foreign := "dddc4c15-d50d-4901-8f54-e80ad598df59"
	broken := "fdc9f2b6-cf74-455e-9a92-014aba669399"
	if _, err := f.db.ExecContext(ctx, `INSERT INTO license_image(object_key,staff_id,content_type,content)
SELECT ?,92,content_type,content FROM license_image WHERE object_key=?`, foreign, own); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(ctx, `INSERT INTO license_image(object_key,staff_id,content_type,content) VALUES (?,91,'image/png',X'89504E470D0A1A0A')`, broken); err != nil {
		t.Fatal(err)
	}
	ref := &merchant.LicenseForApplication{ApplicationId: current.Id, Version: current.Version}
	for _, tc := range []struct{ label, invalid string }{
		{"旧 URL", "https://private.example/legacy.png?token=fixture"}, {"不存在", missing}, {"他人文件", foreign}, {"截断", broken},
	} {
		t.Run(tc.label, func(t *testing.T) {
			if _, err := f.db.ExecContext(ctx, `UPDATE merchant_application SET license_images=JSON_ARRAY(?,?) WHERE id=?`, own, tc.invalid, current.Id); err != nil {
				t.Fatal(err)
			}
			ref.Key = tc.invalid
			want := licenseResubmitRequired
			if strings.HasPrefix(tc.invalid, "https://") {
				want = errs.NotFound
				ops, err := f.s.GetOpsApplication(ctx, &merchant.ByIdReq{Id: current.Id})
				if err != nil || len(ops.GetInput().GetLicenseImages()) != 0 {
					t.Fatalf("旧 URL 不应出现在运营详情: %v", err)
				}
			}
			if _, err := f.s.GetApplicationLicense(ctx, ref); !errs.Is(err, want) {
				t.Fatalf("不合格资质预览: %v", err)
			}
			if _, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: current.Id, Version: current.Version, Approve: true}); !errs.Is(err, licenseResubmitRequired) {
				t.Fatalf("不合格资质不得通过: %v", err)
			}
			app, err := f.s.GetById(ctx, &merchant.ByIdReq{Id: current.Id})
			if err != nil || app.GetShopId() != 0 || app.GetStatus() != "pending_review" || app.GetVersion() != current.Version {
				t.Fatalf("失败审核改变了申请或建店: %v", err)
			}
		})
	}
	if _, err := f.db.ExecContext(ctx, `UPDATE merchant_application SET license_images=JSON_ARRAY('https://private.example/legacy.png') WHERE id=?`, current.Id); err != nil {
		t.Fatal(err)
	}
	rejected, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{
		ApplicationId: current.Id, Version: current.Version, RejectReason: ptr("请重新上传执照"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ops, err := f.s.GetOpsApplication(ctx, &merchant.ByIdReq{Id: current.Id})
	if err != nil || ops.GetRejectReason() == "" || ops.GetInput().GetCreditCode() != "" || len(ops.GetInput().GetLicenseImages()) != 0 {
		t.Fatalf("历史驳回详情只保留审阅结果: %v", err)
	}
	saved, err := f.s.SaveApplication(ctx, &merchant.SaveApplicationReq{Id: rejected.Id, Version: rejected.Version, Input: in})
	if err != nil {
		t.Fatal(err)
	}
	next, err := f.s.SubmitApplication(ctx, &merchant.SubmitApplicationReq{Id: saved.Id, Version: saved.Version, ApplicantStaffId: in.ApplicantStaffId})
	if err != nil {
		t.Fatal(err)
	}
	ref.Key, ref.Version = own, next.Version
	if _, err := f.s.GetApplicationLicense(ctx, ref); err != nil {
		t.Fatalf("旧 URL 被驳回后未能换成有效重提: %v", err)
	}
}
