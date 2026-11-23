// Package aftersalepolicy 定义买家售后与结算共用的业务期限。
package aftersalepolicy

import "time"

// ApplicationWindow 是买家可申请售后的时长，截止时刻仍可申请。
const ApplicationWindow = 15 * 24 * time.Hour
