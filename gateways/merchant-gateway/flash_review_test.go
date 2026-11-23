package main

import (
	"context"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"
	"strings"
	"testing"
)

type reviewStaff struct{ couponStaffRPC }

func (m *reviewStaff) GetStaffAccess(ctx context.Context, req *merchant.StaffShopReq, opts ...callopt.Option) (*merchant.StaffAccess, error) {
	access, err := m.couponStaffRPC.GetStaffAccess(ctx, req, opts...)
	if err == nil && access.Role == "owner" {
		access.Permissions = append(access.Permissions, "reviews.reply", "reviews.view", "reviews.appeal")
	}
	return access, err
}

type shopFlashProbe struct {
	shopCouponRPC
	calls int
	input *marketing.ShopFlashInput
}

func (m *shopFlashProbe) SubmitShopFlash(_ context.Context, in *marketing.ShopFlashInput, _ ...callopt.Option) (*marketing.FlashRegistrationRow, error) {
	m.calls++
	m.input = in
	return &marketing.FlashRegistrationRow{Id: 9007199254740993, Input: in.Registration, Session: &marketing.FlashSession{Id: in.Registration.SessionId, Input: &marketing.FlashSessionInput{}}, Status: "pending"}, nil
}

type shopReviewProbe struct {
	productmanageservice.Client
	writes int
	input  *product.ShopReviewWrite
	page   *product.ShopReviewsReq
}

func (m *shopReviewProbe) WriteShopReview(_ context.Context, in *product.ShopReviewWrite, _ ...callopt.Option) (*product.ShopReview, error) {
	m.writes++
	m.input = in
	return &product.ShopReview{Id: in.Id, Reply: &in.Text}, nil
}
func (m *shopReviewProbe) ListShopReviews(_ context.Context, in *product.ShopReviewsReq, _ ...callopt.Option) (*product.ShopReviews, error) {
	m.page = in
	return &product.ShopReviews{Items: []*product.ShopReview{}, Counts: &product.ReviewCounts{Good: 2}}, nil
}
func TestMerchantFlashAndReviewRoutes(t *testing.T) {
	g := testGateway(t, &reviewStaff{})
	f := new(shopFlashProbe)
	reviews := new(shopReviewProbe)
	g.shopCoupons = f
	g.products = reviews
	hz := server.New()
	g.register(hz)
	owner := testToken(t, g, 70, 101)
	staff := testToken(t, g, 70, 102)
	path := "/flash-sales/sessions/88/registrations"
	body := `{"sku_id":"9007199254740993","flash_price_cents":39,"quantity":4,"per_user_limit":2,"shop_id":"102"}`
	request(t, hz, "POST", path, staff, "same", body, 403)
	for range 2 {
		got := request(t, hz, "POST", path, owner, "same", body, 201)
		if !strings.Contains(got, `"id":"9007199254740993"`) {
			t.Fatal(got)
		}
	}
	if f.calls != 1 || f.input.Registration.ShopId != 101 || f.input.Registration.SessionId != 88 || f.input.Registration.SkuId != 9007199254740993 {
		t.Fatal(f.input)
	}
	list := request(t, hz, "GET", "/reviews?rating=bad&replied=0&page=2&page_size=7", owner, "", "", 200)
	if reviews.page.ShopId != 101 || reviews.page.Offset != 7 || !reviews.page.IsSetReplied() || reviews.page.GetReplied() || !strings.Contains(list, `"good":2`) {
		t.Fatal(list, reviews.page)
	}
	for _, action := range []string{"appeal", "reply"} {
		path := "/reviews/9007199254740993/" + action
		body := `{"reason":"申诉说明","content":"回复内容","shop_id":"102"}`
		request(t, hz, "POST", path, staff, action, body, 403)
		for range 2 {
			request(t, hz, "POST", path, owner, action, body, 200)
		}
		if reviews.input.Action != action || reviews.input.ShopId != 101 || reviews.input.Id != 9007199254740993 || (action == "appeal" && reviews.input.Text != "申诉说明") || (action == "reply" && reviews.input.Text != "回复内容") {
			t.Fatal(reviews.input)
		}
	}
	if reviews.writes != 2 {
		t.Fatal(reviews.writes)
	}
}

type candidateCatalogProbe struct {
	productmanageservice.Client
	query *product.FlashCandidateQuery
}

func (p *candidateCatalogProbe) ListFlashCandidates(_ context.Context, q *product.FlashCandidateQuery, _ ...callopt.Option) (*product.FlashCandidatePage, error) {
	p.query = q
	return &product.FlashCandidatePage{Total: 40, Items: []*product.MerchantSku{{SkuId: 345}}}, nil
}

type candidateStockProbe struct {
	inventoryservice.Client
	query *inventory.ShopStockReq
}

func (p *candidateStockProbe) ListShopStock(_ context.Context, q *inventory.ShopStockReq, _ ...callopt.Option) (*inventory.ShopStockResp, error) {
	p.query = q
	return &inventory.ShopStockResp{Items: []*inventory.ShopStockRow{{SkuId: 345, Available: 7}}}, nil
}
func TestShopFlashCandidateExactStock(t *testing.T) {
	g := testGateway(t, &reviewStaff{})
	prod := new(candidateCatalogProbe)
	stock := new(candidateStockProbe)
	g.products = prod
	g.inventory = stock
	g.shopCoupons = new(shopFlashProbe)
	hz := server.New()
	g.register(hz)
	result := request(t, hz, "GET", "/flash-sales/skus?page=3&page_size=10&q=red", testToken(t, g, 70, 101), "", "", 200)
	if prod.query.ShopId != 101 || prod.query.Offset != 20 || prod.query.Q != "red" || stock.query.ShopId != 101 || len(stock.query.SkuIds) != 1 || stock.query.SkuIds[0] != 345 || !strings.Contains(result, `"available":7`) {
		t.Fatal(prod.query, stock.query, result)
	}
}
