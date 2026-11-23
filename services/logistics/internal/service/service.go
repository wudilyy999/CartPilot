// Package service 实现运单与按运单隔离的轨迹、状态和本地事件。
package service

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"
	"unicode/utf8"

	logistics "github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/logistics/mockcarrier"
	"github.com/go-sql-driver/mysql"
)

type Service struct {
	db         *sql.DB
	ids        *idgen.Generator
	events     *outbox.Writer
	carrierKey ed25519.PublicKey
}

func New(db *sql.DB, ids *idgen.Generator, carrierKey ed25519.PublicKey) *Service {
	return &Service{db: db, ids: ids, carrierKey: carrierKey, events: outbox.NewWriter(ids, "logistics")}
}

func validText(v string, max int) bool {
	return utf8.ValidString(v) && len(v) > 0 && utf8.RuneCountInString(v) <= max
}

func (s *Service) CreateShipment(ctx context.Context, req *logistics.CreateShipmentReq) (*logistics.Shipment, error) {
	if !validText(req.GetOrderNo(), 32) || !validText(req.GetCarrier(), 32) || !validText(req.GetWaybillNo(), 64) {
		return nil, errs.Invalid("运单参数不合法")
	}
	id, err := s.ids.Next()
	if err != nil {
		return nil, err
	}
	// 两条唯一索引的并发写入偶尔会死锁。仅重试 MySQL 已明确回滚的单条写入。
	for range 4 {
		_, err = s.db.ExecContext(ctx, `INSERT INTO shipment (id, waybill_no, carrier, order_no, status, created_at, updated_at)
VALUES (?, ?, ?, ?, 'created', UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`, id, req.GetWaybillNo(), req.GetCarrier(), req.GetOrderNo())
		var dbErr *mysql.MySQLError
		if !errors.As(err, &dbErr) || dbErr.Number != 1213 || string(dbErr.SQLState[:]) != "40001" {
			break
		}
	}
	if store.IsDuplicate(err) {
		existing, queryErr := s.queryShipment(ctx, "order_no=?", req.GetOrderNo())
		if errors.Is(queryErr, errs.NotFound) {
			return nil, errs.Business("WAYBILL_EXISTS", "该承运商的运单已属于其他订单")
		}
		if queryErr != nil {
			return nil, queryErr
		}
		if existing.Carrier != req.Carrier || existing.WaybillNo != req.WaybillNo {
			return nil, errs.Business("SHIPMENT_ORDER_CONFLICT", "该订单已使用其他承运商或运单号")
		}
		return existing, nil
	}
	if err != nil {
		return nil, fmt.Errorf("logistics: 创建运单: %w", err)
	}
	return &logistics.Shipment{WaybillNo: req.WaybillNo, Carrier: req.Carrier, OrderNo: req.OrderNo, Status: "created"}, nil
}

func (s *Service) GetByOrder(ctx context.Context, req *logistics.ByOrderReq) (*logistics.Shipment, error) {
	if !validText(req.GetOrderNo(), 32) {
		return nil, errs.Invalid("订单号不合法")
	}
	return s.queryShipment(ctx, "order_no=?", req.GetOrderNo())
}

func (s *Service) queryShipment(ctx context.Context, cond string, args ...any) (*logistics.Shipment, error) {
	var sh logistics.Shipment
	var delivered sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT waybill_no, carrier, order_no, status, delivered_at FROM shipment WHERE `+cond, args...).
		Scan(&sh.WaybillNo, &sh.Carrier, &sh.OrderNo, &sh.Status, &delivered)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("logistics: 查询运单: %w", err)
	}
	if delivered.Valid {
		ms := delivered.Time.UnixMilli()
		sh.DeliveredAtMs = &ms
	}
	return &sh, nil
}

var eventRank = map[string]int{"picked": 1, "in_transit": 2, "out_for_delivery": 3, "exception": 4, "delivered": 5}

func (s *Service) ReportEvents(ctx context.Context, req *logistics.ReportEventsReq) (*logistics.Empty, error) {
	if !validText(req.GetCarrier(), 32) || !validText(req.GetWaybillNo(), 64) || len(req.GetEvents()) == 0 || len(req.GetEvents()) > 200 {
		return nil, errs.Invalid("运单或轨迹批次不合法，每批需有 1–200 条")
	}
	now := time.Now()
	maxTime := now.Add(5 * time.Minute).UnixMilli()
	for _, ev := range req.GetEvents() {
		if ev == nil || eventRank[ev.GetEventCode()] == 0 || ev.GetEventTimeMs() <= 0 || ev.GetEventTimeMs() > maxTime || !utf8.ValidString(ev.GetDescription()) || utf8.RuneCountInString(ev.GetDescription()) > 500 {
			return nil, errs.Invalid("轨迹事件码、时间或描述不合法，时间最多允许未来 5 分钟")
		}
	}
	if len(s.carrierKey) == 0 {
		return nil, errs.Degraded("carrier_callback")
	}
	if req.GetTimestampMs() < now.Add(-5*time.Minute).UnixMilli() || req.GetTimestampMs() > maxTime || len(req.GetSignature()) != 2*ed25519.SignatureSize {
		return nil, errs.PermissionDenied
	}
	signature, err := hex.DecodeString(req.GetSignature())
	if err != nil {
		return nil, errs.PermissionDenied
	}
	message, err := mockcarrier.Message(req)
	if err != nil {
		return nil, err
	}
	if !ed25519.Verify(s.carrierKey, message, signature) {
		return nil, errs.PermissionDenied
	}
	events := slices.Clone(req.GetEvents())
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].EventTimeMs == events[j].EventTimeMs {
			return eventRank[events[i].EventCode] > eventRank[events[j].EventCode]
		}
		return events[i].EventTimeMs < events[j].EventTimeMs
	})
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var shipmentID int64
		var orderNo, status string
		var watermark, delivered sql.NullTime
		err := tx.QueryRowContext(ctx, `SELECT id, order_no, status, last_event_time, delivered_at FROM shipment WHERE carrier=? AND waybill_no=? FOR UPDATE`, req.Carrier, req.WaybillNo).
			Scan(&shipmentID, &orderNo, &status, &watermark, &delivered)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		changed := false
		for _, ev := range events {
			at := time.UnixMilli(ev.EventTimeMs).UTC()
			id, err := s.ids.Next()
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO tracking_event (id, shipment_id, event_time, event_code, description, created_at)
VALUES (?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, id, shipmentID, at, ev.EventCode, ev.Description)
			if store.IsDuplicate(err) {
				var description string
				if err := tx.QueryRowContext(ctx, `SELECT description FROM tracking_event
WHERE shipment_id=? AND event_time=? AND event_code=?`, shipmentID, at, ev.EventCode).Scan(&description); err != nil {
					return err
				}
				if description != ev.Description {
					return errs.IdempotencyReused
				}
				continue
			}
			if err != nil {
				return err
			}
			changed = true
			tag := "updated"
			latest := !watermark.Valid || at.After(watermark.Time)
			sameTimeException := watermark.Valid && at.Equal(watermark.Time) && status == "in_transit"
			if latest {
				watermark = sql.NullTime{Time: at, Valid: true}
			}
			switch {
			case ev.EventCode == "delivered" && status != "delivered":
				// 签收是终态：无论是否晚于已有轨迹到达，首次签收即转终态并只发一次 logistics.delivered。
				status, tag = "delivered", "delivered"
				delivered = sql.NullTime{Time: at, Valid: true}
			case ev.EventCode == "delivered" && at.Before(delivered.Time):
				// 已签收后再收到更早的签收轨迹：只把签收时间修正为最早一次，不重复发事件。
				delivered = sql.NullTime{Time: at, Valid: true}
			case (latest || sameTimeException) && status != "delivered" && ev.EventCode == "exception":
				status, tag = "exception", "exception"
			case latest && status != "delivered":
				status = "in_transit"
			}
			if _, err := s.events.Add(ctx, tx, outbox.Event{Topic: "vc_logistics", Tag: tag, Type: "logistics." + tag, ShardingKey: orderNo,
				Data: map[string]any{"order_no": orderNo, "carrier": req.Carrier, "waybill_no": req.WaybillNo, "event_time_ms": ev.EventTimeMs, "event_code": ev.EventCode, "status": status}}); err != nil {
				return err
			}
		}
		if !changed {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE shipment SET status=?, last_event_time=?, delivered_at=?, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, status, watermark, delivered, shipmentID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("logistics: 上报轨迹: %w", err)
	}
	return &logistics.Empty{}, nil
}

func (s *Service) GetTracking(ctx context.Context, req *logistics.ByWaybillReq) (*logistics.TrackingResp, error) {
	if !validText(req.GetCarrier(), 32) || !validText(req.GetWaybillNo(), 64) {
		return nil, errs.Invalid("承运商或运单号不合法")
	}
	sh, err := s.queryShipment(ctx, "carrier=? AND waybill_no=?", req.Carrier, req.WaybillNo)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.event_time, e.event_code, e.description FROM tracking_event e JOIN shipment s ON s.id=e.shipment_id WHERE s.carrier=? AND s.waybill_no=? ORDER BY e.event_time, e.id`, req.Carrier, req.WaybillNo)
	if err != nil {
		return nil, fmt.Errorf("logistics: 查询轨迹: %w", err)
	}
	defer rows.Close()
	events := []*logistics.TrackEvent{}
	for rows.Next() {
		var ev logistics.TrackEvent
		var at time.Time
		if err := rows.Scan(&at, &ev.EventCode, &ev.Description); err != nil {
			return nil, err
		}
		ev.EventTimeMs = at.UnixMilli()
		events = append(events, &ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &logistics.TrackingResp{Shipment: sh, Events: events}, nil
}
