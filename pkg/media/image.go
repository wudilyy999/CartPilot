package media

import (
	"bytes"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
)

const MaxImageSize = 5 << 20
const maxPixels = 16_000_000

// 先限制解码像素数，再读完整图像，避免只有文件头的损坏图片进入审核。
func ValidImage(content []byte, mime string) bool {
	if len(content) == 0 || len(content) > MaxImageSize ||
		(mime != "image/jpeg" && mime != "image/png" && mime != "image/webp") || http.DetectContentType(content) != mime {
		return false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil || config.Height <= 0 || config.Width <= 0 || config.Width > maxPixels/config.Height {
		return false
	}
	_, _, err = image.Decode(bytes.NewReader(content))
	return err == nil
}
