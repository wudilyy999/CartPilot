namespace java dev.cartpilot.contract.llm
// 流式接口走同一服务 HTTP /stream；此接口供 Kitex 内部批处理与运营端查询调用。
struct GenerateReq { 1: required string call_id; 2: required string run_id; 3: required string subject; 4: required string messages_json; 5: required string tools_json; 6: required i32 max_tokens; 7: required string scene }
struct GenerateResp { 1: required string chunks_json; 2: required string usage_json }
struct Empty {}
struct StatusResp { 1: required bool available }
struct JSONResp { 1: required string json }
// from、to 为 RFC3339 时间，区间不超过 31 天。
struct MeteringReq { 1: required string from; 2: required string to }
service LLMService {
  GenerateResp Generate(1: GenerateReq req)
  StatusResp Status(1: Empty req)
  // A-AI-02 读侧：各场景主备模型、首包超时、日配额与主模型熔断状态。
  JSONResp Routes(1: Empty req)
  // A-AI-01 的模型调用计量：按日、场景、模型汇总。
  JSONResp Metering(1: MeteringReq req)
}
