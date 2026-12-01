// notify 服务：站内信、已读与未读计数（docs/platform/04 §11、09 §12）。ID i64，时间 UTC 毫秒。
namespace java dev.cartpilot.contract.notify

struct SendReq {
  1: required string user_type       // buyer / merchant
  2: required i64 user_id
  3: required string type            // buyer: trade/aftersale/promotion/assistant/system；merchant: order/aftersale/audit/platform
  4: required string title
  5: required string body
  6: optional string link
  7: required string idempotency_key // 1–128 字符，按收件人隔离；同键异载荷返回冲突
}
struct Message {
  1: required i64 id
  2: required string type
  3: required string title
  4: required string body
  5: optional string link
  6: required i64 created_at_ms
  7: optional i64 read_at_ms
}
struct Empty { }

struct ListReq {
  1: required string user_type
  2: required i64 user_id
  3: optional string type
  4: optional string cursor
  5: required i32 limit             // 1–50
}
struct ListResp {
  1: required list<Message> items
  2: required bool has_more
  3: optional string next_cursor
}
struct MarkReadReq {
  1: required string user_type
  2: required i64 user_id
  3: optional list<i64> ids          // 不传表示全部已读；空列表不操作；最多 200 个正数 ID
  4: optional string type            // 仅在全部已读时生效：只标记该类型
}
struct CountReq { 1: required string user_type; 2: required i64 user_id }
struct CountResp { 1: required i32 unread }

service NotifyService {
  i64 Send(1: SendReq req)
  ListResp List(1: ListReq req)
  Empty MarkRead(1: MarkReadReq req)
  CountResp UnreadCount(1: CountReq req)
}
