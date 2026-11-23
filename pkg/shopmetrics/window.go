// Package shopmetrics 定义经营报表共用的北京时间自然日与左闭右开区间。
package shopmetrics

import (
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

var Shanghai = time.FixedZone("Asia/Shanghai", 8*3600)

const MaxDays = 92

func Bounds(w *shopstats.Window) (time.Time, time.Time, error) {
	if w == nil {
		return time.Time{}, time.Time{}, errs.Invalid("缺少经营统计区间")
	}
	from, end := time.UnixMilli(w.GetFromMs()).UTC(), time.UnixMilli(w.GetUntilMs()).UTC()
	local := from.In(Shanghai)
	if w.GetShopId() <= 0 || w.GetFromMs() <= 0 || end.Before(from) || end.Sub(from) > MaxDays*24*time.Hour || local.Hour() != 0 || local.Minute() != 0 || local.Second() != 0 || local.Nanosecond() != 0 {
		return from, end, errs.Invalid("店铺或经营统计区间无效")
	}
	return from, end, nil
}

func SourceLabel(key string) string {
	switch key {
	case "search":
		return "搜索"
	case "feed":
		return "推荐流"
	case "shop":
		return "店铺页"
	case "flash":
		return "活动会场"
	case "assistant":
		return "助手推荐"
	case "direct":
		return "直接或其他"
	}
	return ""
}
