package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"
	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/media"
)

const imageURL = routePrefix + "/uploads/objects/"

var imageKey = regexp.MustCompile(`^[1-9][0-9]{0,18}-[0-9a-f]{32}$`)

var catalogImage = regexp.MustCompile(`^(?:[A-Za-z0-9_-]+|placeholder/[A-Za-z0-9_-]+|(?:img/|/products/|/media/)(?:[A-Za-z0-9_-]+/)*[A-Za-z0-9_.-]+\.(?i:jpe?g|png|webp))$`)
var imageDecoders = make(chan struct{}, 2)

// 首次有效 PUT 原子绑定幂等键及内容，存储失败后仅允许原请求继续。
var bindImage = redis.NewScript(`local ticket = redis.call('GET', KEYS[1])
if not ticket then return 0 end
if ticket == ARGV[2] then return 1 end
if ticket ~= ARGV[1] then return -1 end
redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[3])
return 1`)

func imageUploadFingerprint(c *app.RequestContext, body []byte) string {
	return fmt.Sprintf("PUT %s\n%s\n%x", c.Request.URI().RequestURI(), c.ContentType(), sha256.Sum256(body))
}

func (g *gateway) registerImages(r *route.RouterGroup) {
	const permission = "products.edit|shop.manage"
	r.POST("/uploads/presign", g.require(permission, g.idempotent(staffSubject, g.reserveImage)))
	r.PUT("/uploads/content/:key", g.require(permission, g.idempotent(staffSubject, g.uploadImage)))
	r.GET("/uploads/objects/:key", g.readImage)
}

func (g *gateway) ticket(c *app.RequestContext, key string) string {
	return g.prefix + "image:" + staffSubject(c) + ":" + key
}

func (g *gateway) reserveImage(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Type string `json:"content_type"`
		Size int    `json:"size"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	if in.Size <= 0 || in.Size > media.MaxImageSize {
		g.fail(ctx, c, errs.New(422, "UPLOAD_TOO_LARGE", "图片大小须在 1 字节至 5 MB 之间"))
		return
	}
	if in.Type != "image/jpeg" && in.Type != "image/png" && in.Type != "image/webp" {
		g.fail(ctx, c, errs.New(422, "UPLOAD_TYPE_INVALID", "只支持 JPG、PNG 或 WebP 图片"))
		return
	}
	key := id(current(c).shop) + "-" + hex.EncodeToString(randBytes(16))
	if err := g.redis.Set(ctx, g.ticket(c, key), fmt.Sprintf("%s:%d", in.Type, in.Size), 5*time.Minute).Err(); err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, map[string]any{"object_key": key, "method": "PUT", "upload_url": routePrefix + "/uploads/content/" + key, "url": imageURL + key, "headers": map[string]string{"Content-Type": in.Type}})
}

func (g *gateway) uploadImage(ctx context.Context, c *app.RequestContext) {
	key := c.Param("key")
	if !imageKey.MatchString(key) || !strings.HasPrefix(key, id(current(c).shop)+"-") {
		g.fail(ctx, c, errs.NotFound)
		return
	}
	ticket := g.ticket(c, key)
	expected, err := g.redis.Get(ctx, ticket).Result()
	if errors.Is(err, redis.Nil) {
		g.fail(ctx, c, errs.NotFound)
		return
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	body := c.Request.Body()
	mime := string(c.ContentType())
	spec := fmt.Sprintf("%s:%d", mime, len(body))
	bound := spec + "\n" + string(c.GetHeader("Idempotency-Key")) + "\n" + c.GetString("merchant.imageFingerprint")
	if strings.Contains(expected, "\n") && expected != bound {
		g.fail(ctx, c, errs.Conflict("upload_bound"))
		return
	}
	if spec != expected && bound != expected {
		g.fail(ctx, c, errs.New(422, "UPLOAD_INVALID", "图片内容、大小或格式与上传申请不符"))
		return
	}
	select {
	case imageDecoders <- struct{}{}:
		valid := media.ValidImage(body, mime)
		<-imageDecoders
		if !valid {
			g.fail(ctx, c, errs.New(422, "UPLOAD_INVALID", "请上传有效的 JPG、PNG 或 WebP 图片"))
			return
		}
	default:
		c.Response.Header.Set("Retry-After", "1")
		g.fail(ctx, c, errs.RateLimited)
		return
	}
	result, err := bindImage.Run(ctx, g.redis, []string{ticket}, spec, bound, int(g.idem.DoneTTL.Seconds())).Int()
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	switch result {
	case 0:
		g.fail(ctx, c, errs.NotFound)
		return
	case -1:
		g.fail(ctx, c, errs.Conflict("upload_bound"))
		return
	}
	put := func() error {
		_, err := g.media.PutObject(ctx, g.imageBucket, key, bytes.NewReader(body), int64(len(body)), minio.PutObjectOptions{ContentType: mime, DisableMultipart: true})
		return err
	}
	err = put()
	if minio.ToErrorResponse(err).Code == "NoSuchBucket" {
		err = g.media.MakeBucket(ctx, g.imageBucket, minio.MakeBucketOptions{Region: "us-east-1"})
		if err == nil || minio.ToErrorResponse(err).Code == "BucketAlreadyOwnedByYou" {
			err = put()
		}
	}
	if err != nil {
		// 凭单已绑定，尚未确认对象写入。保留原指纹，仅由一致的重试补写相同字节。
		if c.GetString("merchant.committed") == "" {
			commit := c.Value("merchant.commit").(func([]byte) error)
			if err := commit([]byte(key)); err != nil {
				g.fail(ctx, c, err)
				return
			}
		}
		g.log.ErrorContext(ctx, "图片存储失败", "code", minio.ToErrorResponse(err).Code)
		g.fail(ctx, c, errs.Degraded("image_upload"))
		return
	}
	c.JSON(http.StatusCreated, map[string]any{"object_key": key, "size": len(body)})
}

func missingImage(err error) bool {
	code := minio.ToErrorResponse(err).Code
	return code == "NoSuchKey" || code == "NoSuchBucket" || code == "NotFound"
}

func (g *gateway) checkImage(ctx context.Context, shop int64, ref string) error {
	key, managed := strings.CutPrefix(ref, imageURL)
	if !managed {
		if ref == "" || catalogImage.MatchString(ref) {
			return nil // 允许清空 Logo，以及已有目录、占位和静态图片引用。
		}
		u, err := url.Parse(ref)
		if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil &&
			!strings.ContainsAny(ref, "\\") && strings.TrimSpace(ref) == ref && strings.IndexFunc(ref, unicode.IsControl) < 0 {
			// 浏览器及代理可能规范化路径，外链不得指回受管 API。
			p := path.Clean("/" + u.Path)
			if p != "/api" && !strings.HasPrefix(p, "/api/") && !strings.ContainsAny(u.Path, "%\\") {
				return nil
			}
		}
		return errs.Invalid("图片引用格式不正确")
	}
	if !imageKey.MatchString(key) || !strings.HasPrefix(key, id(shop)+"-") {
		return errs.Invalid("请选择本店已上传的图片")
	}
	_, err := g.media.StatObject(ctx, g.imageBucket, key, minio.StatObjectOptions{})
	if missingImage(err) {
		return errs.Invalid("图片尚未上传成功")
	}
	return err
}

func (g *gateway) readImage(ctx context.Context, c *app.RequestContext) {
	key := c.Param("key")
	if !imageKey.MatchString(key) {
		g.fail(ctx, c, errs.NotFound)
		return
	}
	core := minio.Core{Client: g.media}
	body, info, _, err := core.GetObject(ctx, g.imageBucket, key, minio.GetObjectOptions{})
	if missingImage(err) {
		g.fail(ctx, c, errs.NotFound)
		return
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.Response.Header.Set("Cache-Control", "public, max-age=31536000, immutable")
	c.Response.Header.Set("X-Content-Type-Options", "nosniff")
	c.Response.Header.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Response.Header.SetContentType(info.ContentType)
	c.Response.SetBodyStream(body, int(info.Size))
}
