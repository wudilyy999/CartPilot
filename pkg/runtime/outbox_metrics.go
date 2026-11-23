package runtime

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	pendingEvents = prometheus.NewGauge(prometheus.GaugeOpts{Name: "voyacart_outbox_pending", Help: "Pending outgoing events from the last successful sample."})
	oldestEvent   = prometheus.NewGauge(prometheus.GaugeOpts{Name: "voyacart_outbox_oldest_seconds", Help: "Age of oldest pending event at sample time."})
	deadStored    = promauto.NewGaugeVec(prometheus.GaugeOpts{Name: "voyacart_dead_letter_records", Help: "Unresolved dead letter records."}, []string{"group"})
	sampleTime    = promauto.NewGaugeVec(prometheus.GaugeOpts{Name: "voyacart_queue_sample_timestamp_seconds", Help: "Time of the last successful queue database sample."}, []string{"queue"})
)

// 数据库慢时保留上次成功的值和采集时间。Prometheus 抓取不占用业务数据库连接。
func queueSampler(app *lifecycle.App, log *slog.Logger, name string, sample func(context.Context) error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	fresh := sampleTime.WithLabelValues(name)
	go func() {
		defer close(done)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			call, stop := context.WithTimeout(ctx, time.Second)
			err := sample(call)
			stop()
			if err == nil {
				fresh.SetToCurrentTime()
			} else if ctx.Err() == nil {
				log.Warn("消息监控采集失败", "queue", name, "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	app.OnStop("metrics-"+name, func(stop context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-stop.Done():
			return stop.Err()
		}
	})
}

func outboxSampler(app *lifecycle.App, log *slog.Logger, db *sql.DB) {
	prometheus.MustRegister(pendingEvents, oldestEvent)
	queueSampler(app, log, "outbox", func(ctx context.Context) error {
		n, age, err := outbox.Stats(ctx, db)
		if err == nil {
			pendingEvents.Set(float64(n))
			oldestEvent.Set(age.Seconds())
		}
		return err
	})
}
