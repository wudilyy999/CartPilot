package idgen

import (
	"fmt"
	"strconv"
	"time"
)

// Shards 是订单库的逻辑分片总数（2 库 × 32 表），见 docs/platform/09 §7。
const Shards = 64

// Gene 计算买家的分片基因。
func Gene(buyerID int64) int { return int(buyerID % Shards) }

// 单号长度：前缀 1 + 时间 17（yyyyMMddHHmmssSSS，UTC）+ 机器号 4 + 序列 4 + 基因 2。
const bizNoLen = 28

// BizNo 由雪花 ID 派生业务单号，例如 T202611130632011230007001207。
// 时间、机器号、序列来自同一个雪花 ID，因此单号与 ID 一样全局唯一；末两位是基因，按单号查询时可直接定位分片。
func BizNo(prefix byte, id int64, gene int) string {
	at, machine, seq := Parts(id)
	at = at.UTC()
	return fmt.Sprintf("%c%s%03d%04d%04d%02d", prefix, at.Format("20060102150405"), at.Nanosecond()/int(time.Millisecond), machine, seq, gene)
}

// ParseGene 从单号末两位取出分片基因。
func ParseGene(no string) (int, error) {
	if len(no) != bizNoLen {
		return 0, fmt.Errorf("idgen: 单号长度 %d 不正确", len(no))
	}
	gene, err := strconv.Atoi(no[bizNoLen-2:])
	if err != nil || gene < 0 || gene >= Shards {
		return 0, fmt.Errorf("idgen: 单号 %q 的分片基因无效", no)
	}
	if _, err := time.Parse("20060102150405", no[1:15]); err != nil {
		return 0, fmt.Errorf("idgen: 单号 %q 的时间段无效", no)
	}
	return gene, nil
}
