// logistics 服务：运单、轨迹上报与查询（docs/platform/04 B-LOG-01、09 §9）。时间 UTC 毫秒。
namespace java dev.cartpilot.contract.logistics

struct CreateShipmentReq {
  1: required string order_no
  2: required string carrier
  3: required string waybill_no
}
struct Shipment {
  1: required string waybill_no
  2: required string carrier
  3: required string order_no
  4: required string status          // created / in_transit / delivered / exception
  5: optional i64 delivered_at_ms
}
struct ByWaybillReq { 1: required string waybill_no; 2: required string carrier }
struct ByOrderReq { 1: required string order_no }

struct TrackEventInput {
  1: required i64 event_time_ms
  2: required string event_code      // picked / in_transit / out_for_delivery / delivered / exception
  3: required string description
}
// 每批最多 200 条，时间必须为正数，最多允许未来 5 分钟的时钟偏差。
struct ReportEventsReq {
  1: required string waybill_no
  2: required list<TrackEventInput> events
  3: required string carrier
  4: optional i64 timestamp_ms       // 签名时间，服务端要求
  5: optional string signature       // Ed25519 签名，服务端要求
}
struct TrackEvent {
  1: required i64 event_time_ms
  2: required string event_code
  3: required string description
}
struct TrackingResp { 1: required Shipment shipment; 2: required list<TrackEvent> events }
struct Empty { }

service LogisticsService {
  Shipment CreateShipment(1: CreateShipmentReq req)
  Shipment GetByOrder(1: ByOrderReq req)
  Empty ReportEvents(1: ReportEventsReq req)
  TrackingResp GetTracking(1: ByWaybillReq req)
}
