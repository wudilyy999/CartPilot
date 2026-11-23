package main

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (g *gateway) registerOnboarding(r *route.RouterGroup) {
	r.GET("/categories", g.require("", g.categories))
	r.GET("/onboarding/applications/current", g.require("", g.currentApplication))
	r.POST("/onboarding/applications", g.require("", g.idempotent(staffSubject, g.saveApplication)))
	r.PUT("/onboarding/applications/:id", g.require("", g.idempotent(staffSubject, g.saveApplication)))
	r.POST("/onboarding/applications/:id/submit", g.require("", g.idempotent(staffSubject, g.submitApplication)))
	r.POST("/onboarding/licenses", g.require("", g.idempotent(staffSubject, g.uploadLicense)))
	r.GET("/onboarding/licenses/:key", g.require("", g.getLicense))
}

func (g *gateway) uploadLicense(ctx context.Context, c *app.RequestContext) {
	key, err := g.merchant.UploadLicense(ctx, &merchant.LicenseUpload{
		ApplicantStaffId: current(c).staff, ContentType: string(c.ContentType()), Content: c.Request.Body(),
	})
	g.respond(ctx, c, http.StatusCreated, map[string]string{"key": key}, err)
}

func (g *gateway) getLicense(ctx context.Context, c *app.RequestContext) {
	result, err := g.merchant.GetStaffLicense(ctx, &merchant.LicenseForStaff{ApplicantStaffId: current(c).staff, Key: c.Param("key")})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"content_type": result.ContentType, "base64": result.Content})
}

const timestampFormat = "2006-01-02T15:04:05.000Z"

func timestamp(ms int64) string {
	return time.UnixMilli(ms).UTC().Format(timestampFormat)
}

func optionalTimestamp(ms int64) string {
	if ms == 0 {
		return ""
	}
	return timestamp(ms)
}

func idsAsStrings(list []int64) []string {
	out := make([]string, 0, len(list))
	for _, n := range list {
		out = append(out, id(n))
	}
	return out
}

func parseIDs(field string, list []string) ([]int64, error) {
	out := make([]int64, 0, len(list))
	for _, raw := range list {
		n, err := parseID(field, raw)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

type itemList[T any] struct {
	Items []T `json:"items"`
}

type categoryAttribute struct {
	Name      string   `json:"name"`
	InputType string   `json:"input_type"`
	Options   []string `json:"options,omitempty"`
	Required  bool     `json:"required"`
}
type categoryView struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Attributes []categoryAttribute `json:"attributes"`
}

func (g *gateway) categories(ctx context.Context, c *app.RequestContext) {
	res, err := g.catalog.GetCategories(ctx, &product.Empty{})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]categoryView, 0, len(res.GetItems()))
	for _, cat := range res.GetItems() {
		attrs := make([]categoryAttribute, 0, len(cat.GetAttributes()))
		for _, a := range cat.GetAttributes() {
			attrs = append(attrs, categoryAttribute{a.GetName(), a.GetInputType(), a.GetOptions(), a.GetRequired()})
		}
		items = append(items, categoryView{id(cat.GetId()), cat.GetName(), attrs})
	}
	c.JSON(http.StatusOK, itemList[categoryView]{items})
}

type applicationView struct {
	ID            string   `json:"id"`
	Status        string   `json:"status"`
	Version       int32    `json:"version"`
	EntityType    string   `json:"entity_type"`
	EntityName    string   `json:"entity_name"`
	CreditCode    string   `json:"credit_code"`
	LegalPerson   string   `json:"legal_person"`
	Contact       string   `json:"contact_name"`
	Phone         string   `json:"contact_phone"`
	ShopName      string   `json:"shop_name"`
	Categories    []string `json:"categories"`
	LicenseImages []string `json:"license_images"`
	RejectReason  string   `json:"reject_reason,omitempty"`
	SubmittedAt   string   `json:"submitted_at,omitempty"`
}

func toApplication(row *merchant.Application) applicationView {
	in := row.GetInput()
	kind := in.GetEntityType()
	if kind == "enterprise" {
		kind = "company"
	}
	return applicationView{
		ID: id(row.GetId()), Status: row.GetStatus(), Version: row.GetVersion(), EntityType: kind,
		EntityName: in.GetEntityName(), CreditCode: in.GetCreditCode(), LegalPerson: in.GetLegalPerson(),
		Contact: in.GetContact(), Phone: in.GetContactPhone(), ShopName: in.GetShopName(),
		Categories: idsAsStrings(in.GetCategoryIds()), LicenseImages: append([]string{}, in.GetLicenseImages()...),
		RejectReason: row.GetRejectReason(), SubmittedAt: optionalTimestamp(row.GetSubmittedAtMs()),
	}
}

func (g *gateway) currentApplication(ctx context.Context, c *app.RequestContext) {
	out, err := g.merchant.GetCurrentApplication(ctx, &merchant.ByStaffReq{ApplicantStaffId: current(c).staff})
	if errs.Is(err, errs.NotFound) {
		c.JSON(http.StatusOK, map[string]any{"application": nil})
		return
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"application": toApplication(out)})
}

var creditCodePattern = regexp.MustCompile(`^[0-9A-HJ-NPQRTUWXY]{2}[0-9]{6}[0-9A-HJ-NPQRTUWXY]{10}$`)

func (g *gateway) saveApplication(ctx context.Context, c *app.RequestContext) {
	staff := current(c).staff
	var row applicationView
	var target int64
	if raw := c.Param("id"); raw != "" {
		var err error
		target, err = parseID("id", raw)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		prev, err := g.merchant.GetCurrentApplication(ctx, &merchant.ByStaffReq{ApplicantStaffId: staff})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		if prev.GetId() != target {
			g.fail(ctx, c, errs.NotFound)
			return
		}
		row = toApplication(prev)
	}
	// 前端每一步只提交该步字段；已存字段由服务端合并，乐观锁必须来自本次请求。
	var in struct {
		applicationView
		Version *int32 `json:"version"`
	}
	in.applicationView = row
	if !g.decode(ctx, c, &in) {
		return
	}
	kind := in.EntityType
	if kind == "company" {
		kind = "enterprise"
	} else if kind != "individual" {
		g.fail(ctx, c, errs.InvalidField("entity_type", "请选择主体类型"))
		return
	}
	code := strings.ToUpper(strings.TrimSpace(in.CreditCode))
	if !creditCodePattern.MatchString(code) {
		g.fail(ctx, c, errs.InvalidField("credit_code", "请输入有效的 18 位统一社会信用代码"))
		return
	}
	categories, err := parseIDs("categories", in.Categories)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	input := &merchant.ApplicationInput{
		ApplicantStaffId: staff, EntityType: kind, EntityName: strings.TrimSpace(in.EntityName), CreditCode: code,
		LegalPerson: strings.TrimSpace(in.LegalPerson), Contact: strings.TrimSpace(in.Contact), ContactPhone: &in.Phone,
		ShopName: &in.ShopName, CategoryIds: categories, LicenseImages: in.LicenseImages,
	}
	if target == 0 {
		row, err := g.merchant.CreateApplication(ctx, input)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		c.JSON(http.StatusCreated, toApplication(row))
		return
	}
	if in.Version == nil || *in.Version < 0 {
		g.fail(ctx, c, errs.InvalidField("version", "请提供申请版本"))
		return
	}
	next, err := g.merchant.SaveApplication(ctx, &merchant.SaveApplicationReq{Id: target, Version: *in.Version, Input: input})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toApplication(next))
}

func (g *gateway) submitApplication(ctx context.Context, c *app.RequestContext) {
	appID, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var in struct {
		Version *int32 `json:"version"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	if in.Version == nil || *in.Version < 0 {
		g.fail(ctx, c, errs.InvalidField("version", "请提供申请版本"))
		return
	}
	next, err := g.merchant.SubmitApplication(ctx, &merchant.SubmitApplicationReq{Id: appID, Version: *in.Version, ApplicantStaffId: current(c).staff})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toApplication(next))
}
