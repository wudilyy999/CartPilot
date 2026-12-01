// 用户身份与权限由已鉴权网关传入；Kitex 端口仅供内网受信调用方访问。
namespace java dev.cartpilot.contract.agent

struct Principal { 1: required i64 id; 2: required string role; 3: required i64 shop_id; 4: required string act; 5: required list<string> scopes }
struct JSONResp { 1: required string json }
struct CreateConversationReq { 1: required Principal principal; 2: required string title }
struct ListReq { 1: required Principal principal; 2: optional i64 before_id; 3: optional string status }
struct ResourceReq { 1: required Principal principal; 2: required i64 id }
struct StartRunReq {
  1: required Principal principal
  2: required i64 conversation_id
  3: required string idempotency_key
  4: required string text
  5: required string page_context_json
}
struct EventsReq { 1: required Principal principal; 2: required i64 run_id; 3: required string after; 4: required i32 block_ms }
struct Event { 1: required string id; 2: required string type; 3: required string data_json }
struct EventsResp { 1: required list<Event> events; 2: required bool done }
struct DecisionReq {
  1: required Principal principal
  2: required i64 proposal_id
  3: required i64 proposal_version
  4: required string decision
  5: required string user_credential
}
struct CreateAutomationReq { 1: required Principal principal; 2: required string idempotency_key; 3: required string kind; 4: required i64 threshold }
struct UpdateAutomationReq { 1: required Principal principal; 2: required i64 id; 3: required string status }
struct FeedbackReq { 1: required Principal principal; 2: required i64 message_id; 3: required string rating; 4: optional string reason }
struct InsightsReq { 1: required Principal principal; 2: required string page; 3: required string user_credential; 4: optional string product_id; 5: optional string order_no }

struct CheckoutSubmitPreviewReq {
  1: required Principal principal
  2: required i64 run_id
  3: required string checkout_session_id
  4: required string user_credential
}

struct ProductDraftReq { 1: required Principal principal; 2: required string idempotency_key; 3: required string input_json }
struct ProductDraftRef { 1: required Principal principal; 2: required string task_id }
service AgentService {
  JSONResp StartProductDraft(1: ProductDraftReq req)
  JSONResp GetProductDraft(1: ProductDraftRef req)
  JSONResp CreateConversation(1: CreateConversationReq req)
  JSONResp ListConversations(1: ListReq req)
  JSONResp GetConversation(1: ResourceReq req)
  JSONResp StartRun(1: StartRunReq req)
  JSONResp GetRun(1: ResourceReq req)
  JSONResp CancelRun(1: ResourceReq req)
  EventsResp ReadEvents(1: EventsReq req)
  JSONResp GetProposal(1: ResourceReq req)
  JSONResp ListProposals(1: ListReq req)
  JSONResp DecideProposal(1: DecisionReq req)
  JSONResp GetInsights(1: InsightsReq req)
  // 托管任务 B-AG-08..10、M-AG-06；删除成功返回 {"deleted":true}，网关转为 204。
  JSONResp ListAutomations(1: ListReq req)
  JSONResp CreateAutomation(1: CreateAutomationReq req)
  JSONResp UpdateAutomation(1: UpdateAutomationReq req)
  JSONResp DeleteAutomation(1: ResourceReq req)
  // 助手记忆与反馈 B-AG-11；删除成功返回 {"deleted":true}，网关转为 204。
  JSONResp ListMemories(1: ListReq req)
  JSONResp DeleteMemory(1: ResourceReq req)
  JSONResp SubmitFeedback(1: FeedbackReq req)
  JSONResp PreviewCheckoutSubmit(1: CheckoutSubmitPreviewReq req)
}

// 运营聚合只输出计数与时长，不返回会话、提示词、工具输入或个人信息。
struct MetricsReq { 1: required i64 from_ms; 2: required i64 to_ms }
struct RunDaily { 1: required string date; 2: required i64 runs; 3: required i64 terminal; 4: required i64 succeeded; 5: required i64 duration_ms }
struct ToolMetric { 1: required string tool; 2: required i64 calls; 3: required i64 failures; 4: required i64 p95_ms }
struct RuntimeMetrics {
  1: required list<RunDaily> daily
  2: required list<ToolMetric> tools
  3: required i64 proposals_created
  4: required i64 proposals_decided
  5: required i64 proposals_confirmed
  6: required i64 automation_triggers
}
service AgentMetricsService {
  RuntimeMetrics GetRuntimeMetrics(1: MetricsReq req)
}
