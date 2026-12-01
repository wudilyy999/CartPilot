// user 服务：买家账号、登录会话、地址（docs/platform/04 §1）。
// 错误通过 Kitex 业务状态错误传递（pkg/rpc），不在 IDL 中声明。时间为 UTC 毫秒。
namespace java dev.cartpilot.contract.user

struct Profile {
  1: required i64 id
  2: required string nickname
  3: required string phone_masked
  4: optional string avatar_key
  5: required i64 member_since_ms
}

struct TokenPair {
  1: required string access_token
  2: required string refresh_token
  3: required i32 expires_in
}

struct SendSmsCodeReq {
  1: required string phone
  2: required string scene          // login / register / reset / bind
  3: required bool captcha_passed   // 网关已完成人机验证
  4: required string ip
}

struct SendSmsCodeResp {
  1: required i32 expires_in
  2: required i32 resend_after
  3: optional string dev_code       // 仅开发环境回显
}

struct LoginReq {
  1: required string phone
  2: optional string password
  3: optional string sms_code
  4: required bool register         // 验证码注册：同时设置密码
  5: required bool captcha_passed
  6: required string device
  7: required string ip
}

struct LoginResp {
  1: required TokenPair tokens
  2: required Profile profile
}

struct RefreshReq {
  1: required string refresh_token
}

struct SessionRef {
  1: required i64 user_id
  2: required string sid
}

struct ResetPasswordReq {
  1: required string phone
  2: required string sms_code
  3: required string new_password
}

struct ChangePasswordReq {
  1: required SessionRef session
  2: required string old_password
  3: required string new_password
}

struct ChangePhoneReq {
  1: required i64 user_id
  2: required string phone
  3: required string sms_code
}

struct UserRef {
  1: required i64 user_id
}

struct SessionInfo {
  1: required string sid
  2: required string device
  3: required string ip
  4: required i64 created_ms
  5: required i64 active_ms
}

struct ListSessionsResp {
  1: required list<SessionInfo> items
}

struct Address {
  1: required i64 id
  2: required string receiver
  3: required string phone_masked
  4: required string region
  5: required string detail
  6: required bool is_default
}

// 下单时取收货地址快照，含完整手机号，只供 order 服务调用。
struct AddressSnapshot {
  1: required i64 id
  2: required string receiver
  3: required string phone
  4: required string region
  5: required string detail
  6: optional bool is_default
}

struct ListAddressesResp {
  1: required list<Address> items
}

struct SaveAddressReq {
  1: required i64 user_id
  2: optional i64 id                // 缺省为新增
  3: required string receiver
  4: optional string phone          // 修改时可不填，保留原手机号
  5: required string region
  6: required string detail
  7: required bool is_default
}

struct AddressRef {
  1: required i64 user_id
  2: required i64 id
}

struct Empty {}

service UserService {
  SendSmsCodeResp SendSmsCode(1: SendSmsCodeReq req)
  LoginResp Login(1: LoginReq req)
  TokenPair Refresh(1: RefreshReq req)
  Empty Logout(1: SessionRef req)
  Empty ResetPassword(1: ResetPasswordReq req)
  Empty ChangePassword(1: ChangePasswordReq req)
  Profile ChangePhone(1: ChangePhoneReq req)
  Profile GetProfile(1: UserRef req)
  ListSessionsResp ListSessions(1: UserRef req)
  Empty RevokeSession(1: SessionRef req)
  ListAddressesResp ListAddresses(1: UserRef req)
  Address SaveAddress(1: SaveAddressReq req)
  Empty DeleteAddress(1: AddressRef req)
  AddressSnapshot GetAddressSnapshot(1: AddressRef req)
}

// 只允许持有运营订单凭据的网关按完整手机号作精确匹配。不存在时 id 省略。
struct OpsBuyerPhoneReq { 1: required string phone }
struct OpsBuyerRef { 1: optional i64 id }
service UserLookupService {
  OpsBuyerRef LookupBuyerByPhone(1: OpsBuyerPhoneReq req)
}
