package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	tc "github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestShopImageUpload(t *testing.T) {
	accounts := &accountRPC{}
	g := testGateway(t, accounts)
	ctx := context.Background()
	secret := fmt.Sprintf("%x", randBytes(24))
	container, err := tc.Run(ctx, "rustfs/rustfs:latest@sha256:ee717072290bec9b11abfc0365f8310b00df1cd9b3639943edae47bdef05044a",
		tc.WithEnv(map[string]string{"RUSTFS_ACCESS_KEY": "audit-user", "RUSTFS_SECRET_KEY": secret}),
		tc.WithExposedPorts("9000/tcp"),
		tc.WithWaitStrategy(wait.ForHTTP("/health/ready").WithPort("9000/tcp").WithStartupTimeout(time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	tc.CleanupContainer(t, container)
	endpoint, err := container.PortEndpoint(ctx, "9000/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	g.media, err = minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4("audit-user", secret, ""), Region: "us-east-1", BucketLookup: minio.BucketLookupPath})
	if err != nil {
		t.Fatal(err)
	}
	g.imageBucket = "shop-images"
	hz := server.New()
	g.register(hz)
	var body bytes.Buffer
	if err := png.Encode(&body, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	token := testToken(t, g, 70, 101)
	input := fmt.Sprintf(`{"size":%d,"content_type":"image/png"}`, body.Len())
	request(t, hz, "POST", "/uploads/presign", "", "", input, 401)
	request(t, hz, "POST", "/uploads/presign", testToken(t, g, 70, 102), "reserve", input, 403)
	request(t, hz, "POST", "/uploads/presign", token, "", input, 400)
	request(t, hz, "POST", "/uploads/presign", token, "large", `{"size":5242881,"content_type":"image/png"}`, 422)
	type reservation struct {
		Upload string `json:"upload_url"`
		URL    string `json:"url"`
	}
	reserve := func(key string) reservation {
		t.Helper()
		var res reservation
		if err := json.Unmarshal([]byte(request(t, hz, "POST", "/uploads/presign", token, key, input, 201)), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	put := func(path, key, mime string, content []byte, want int) string {
		t.Helper()
		w := ut.PerformRequest(hz.Engine, "PUT", path, &ut.Body{Body: bytes.NewReader(content), Len: len(content)},
			ut.Header{Key: "Content-Type", Value: mime}, ut.Header{Key: "Idempotency-Key", Value: key}, ut.Header{Key: "Authorization", Value: "Bearer " + token})
		if w.Code != want {
			t.Fatalf("上传状态 %d，预期 %d: %s", w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	r := reserve("reserve")
	if reserve("reserve") != r {
		t.Fatal("申请重试产生不同对象")
	}
	request(t, hz, "POST", "/uploads/presign", token, "reserve", `{"size":1,"content_type":"image/png"}`, 409)
	if err := g.checkImage(ctx, 101, r.URL); err == nil {
		t.Fatal("空对象被接受")
	}
	put(r.Upload, "", "image/png", body.Bytes(), 400)
	put(r.Upload, "bad", "image/png", bytes.Repeat([]byte("x"), body.Len()), 422)
	// 饱和时快速退让，释放槽位后仍能以原键继续。
	for range cap(imageDecoders) {
		imageDecoders <- struct{}{}
	}
	func() {
		defer func() {
			for range cap(imageDecoders) {
				<-imageDecoders
			}
		}()
		put(r.Upload, "write", "image/png", body.Bytes(), 429)
	}()
	// 让存储明确失败，验证绑定保留并可恢复。
	bucket := g.imageBucket
	g.imageBucket = "invalid bucket"
	put(r.Upload, "write", "image/png", body.Bytes(), 503)
	g.imageBucket = bucket
	put(r.Upload, "write", "image/jpeg", body.Bytes(), 409)
	put(r.Upload, "write", "image/png", bytes.Repeat([]byte("z"), body.Len()), 409)
	put(r.Upload, "other", "image/png", body.Bytes(), 409)
	out := put(r.Upload, "write", "image/png", body.Bytes(), 201)
	if replay := put(r.Upload, "write", "image/png", body.Bytes(), 201); replay != out {
		t.Fatal("写入重放结果变化")
	}
	put(r.Upload, "write", "image/jpeg", body.Bytes(), 409)
	put(r.Upload, "write", "image/png", bytes.Repeat([]byte("z"), body.Len()), 409)
	accounts.frozen = true
	put(r.Upload, "write", "image/png", body.Bytes(), 403)
	accounts.frozen = false
	if err := g.checkImage(ctx, 101, r.URL); err != nil {
		t.Fatal(err)
	}
	if err := g.checkImage(ctx, 102, r.URL); err == nil {
		t.Fatal("跨店引用被接受")
	}
	// 两个幂等键并发使用同一凭单时只能有一个写入者。
	parallel := reserve("parallel")
	codes := make(chan int, 2)
	for _, k := range []string{"parallel-a", "parallel-b"} {
		go func() {
			response := ut.PerformRequest(hz.Engine, "PUT", parallel.Upload, &ut.Body{Body: bytes.NewReader(body.Bytes()), Len: body.Len()},
				ut.Header{Key: "Content-Type", Value: "image/png"}, ut.Header{Key: "Idempotency-Key", Value: k}, ut.Header{Key: "Authorization", Value: "Bearer " + token})
			codes <- response.Code
		}()
	}
	first, second := <-codes, <-codes
	if !(first == 201 && second == 409 || first == 409 && second == 201) {
		t.Fatalf("并发写入得到 %d、%d", first, second)
	}
	w := ut.PerformRequest(hz.Engine, "GET", r.URL, nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), body.Bytes()) {
		t.Fatal("公开读取内容与上传不一致")
	}
	request(t, hz, "GET", strings.TrimPrefix(r.URL, routePrefix)+"x", "", "", "", 404)
}

func TestShopImageReferences(t *testing.T) {
	g := &gateway{}
	for _, ref := range []string{"", "camp-lamp-1", "placeholder/headphones", "img/products/12.jpg", "/products/lantern.webp", "/media/products/12/cover.webp", "https://catalog.example.invalid/image.webp?v=1"} {
		if err := g.checkImage(context.Background(), 101, ref); err != nil {
			t.Errorf("已有图片 %q 被拒绝: %v", ref, err)
		}
	}
	for _, ref := range []string{"/unknown", "data:image/png,invalid", "//catalog.example.invalid/a", "/products/../api/a", "https://shop.example.invalid" + imageURL + "invalid", imageURL + "invalid", "/api/merchant/v1/uploads/content/key"} {
		if err := g.checkImage(context.Background(), 101, ref); err == nil {
			t.Errorf("无效图片引用被接受: %q", ref)
		}
	}
}
