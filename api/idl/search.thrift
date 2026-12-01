namespace java dev.cartpilot.contract.search
include "product.thrift"

struct SuggestReq { 1: required string q }
struct Terms { 1: required list<string> items }
struct Empty {}

service SearchService {
  product.SearchResp Search(1: product.SearchReq req)
  Terms Suggest(1: SuggestReq req)
  Terms Hot(1: Empty req)
}
