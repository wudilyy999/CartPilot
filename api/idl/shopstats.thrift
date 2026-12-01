// 商家经营页按北京时间自然日读取，时间范围为 UTC 毫秒左闭右开。
namespace java dev.cartpilot.contract.shopstats
struct Window { 1: required i64 shop_id; 2: required i64 from_ms; 3: required i64 until_ms }
struct PaidDay { 1: required string date; 2: required i64 pay_cents; 3: required i64 orders }
struct PaidDays { 1: required list<PaidDay> items }
struct RefundDay { 1: required string date; 2: required i64 cents }
struct RefundDays { 1: required list<RefundDay> items }
struct RankQuery { 1: required Window window; 2: required string by }
struct RankedProduct { 1: required i64 spu_id; 2: required string title; 3: required string image; 4: required i64 sales; 5: required i64 pay_cents }
struct Ranking { 1: required list<RankedProduct> items }
struct Visit { 1: required i64 spu_id; 2: required binary visitor_hash; 3: required string source }
struct TrafficCount { 1: required string date; 2: required string source; 3: required i64 visitors }
struct Traffic { 1: required list<TrafficCount> items }
