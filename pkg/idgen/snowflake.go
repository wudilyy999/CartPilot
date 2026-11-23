// Package idgen 生成雪花 ID 与带分片基因的业务单号（docs/platform/08 §2.2）。
//
// 布局：1 位符号 + 41 位毫秒时间（自 Epoch 起）+ 10 位机器号 + 12 位序列。
// 机器号由 etcd 租约分配（见 lease.go），不依赖主机名或副本序号。
package idgen

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	machineBits  = 10
	sequenceBits = 12
	MaxMachine   = 1<<machineBits - 1
	maxSequence  = 1<<sequenceBits - 1
	// 时钟回拨不超过该值时等待追平，超过则拒绝发号。
	maxBackwardWait = 5 * time.Millisecond
)

// Epoch 为 2026-01-01T00:00:00Z，41 位时间可用约 69 年。
var Epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

var (
	ErrClockBackward = errors.New("idgen: 时钟回拨超过 5ms，拒绝发号")
	ErrLeaseLost     = errors.New("idgen: 机器号租约已丢失，拒绝发号")
)

type Generator struct {
	mu      sync.Mutex
	machine int64
	lastMs  int64
	seq     int64
	now     func() time.Time
	sleep   func(time.Duration)
	lease   *MachineLease
}

func New(machine int) (*Generator, error) {
	if machine < 0 || machine > MaxMachine {
		return nil, fmt.Errorf("idgen: 机器号 %d 超出范围 [0,%d]", machine, MaxMachine)
	}
	return &Generator{machine: int64(machine), now: time.Now, sleep: time.Sleep}, nil
}

// FromLease 创建与 etcd 租约绑定的发号器：租约丢失后 Next 返回 ErrLeaseLost。
func FromLease(l *MachineLease) *Generator {
	return &Generator{machine: int64(l.Machine), now: time.Now, sleep: time.Sleep, lease: l}
}

func (g *Generator) Next() (int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lease != nil {
		if err := g.lease.Check(context.Background()); err != nil {
			return 0, err
		}
	}
	ms := g.now().Sub(Epoch).Milliseconds()
	if ms < g.lastMs {
		back := time.Duration(g.lastMs-ms) * time.Millisecond
		if back > maxBackwardWait {
			return 0, fmt.Errorf("%w（回拨 %v）", ErrClockBackward, back)
		}
		g.sleep(back)
		ms = g.now().Sub(Epoch).Milliseconds()
		if ms < g.lastMs {
			return 0, fmt.Errorf("%w（等待后仍落后 %dms）", ErrClockBackward, g.lastMs-ms)
		}
	}
	seq := g.seq
	if ms == g.lastMs {
		seq = (seq + 1) & maxSequence
		if seq == 0 {
			for ms <= g.lastMs {
				g.sleep(time.Duration(g.lastMs-ms+1) * time.Millisecond)
				ms = g.now().Sub(Epoch).Milliseconds()
			}
		}
	} else {
		seq = 0
	}
	// 回拨等待或序列耗尽时，租约可能已被撤销。
	if g.lease != nil {
		if err := g.lease.Check(context.Background()); err != nil {
			return 0, err
		}
	}
	g.lastMs, g.seq = ms, seq
	return ms<<(machineBits+sequenceBits) | g.machine<<sequenceBits | seq, nil
}

// Parts 拆出 ID 的生成时间、机器号与序列。
func Parts(id int64) (at time.Time, machine, seq int64) {
	ms := id >> (machineBits + sequenceBits)
	return Epoch.Add(time.Duration(ms) * time.Millisecond), id >> sequenceBits & MaxMachine, id & maxSequence
}
