// merchant 服务：入驻申请、店铺、员工关联、经营类目与运费模板（docs/platform/05 §1-3、09 §2）。ID i64，金额分，时间 UTC 毫秒。
namespace java dev.cartpilot.contract.merchant

struct ApplicationInput {
  1: required i64 applicant_staff_id    // 申请人运营账号 id
  2: required string entity_type        // individual / enterprise
  3: required string entity_name
  4: required string credit_code         // 统一社会信用代码
  5: required string legal_person
  6: required string contact
  7: optional string contact_phone
  8: optional string shop_name
  9: optional list<i64> category_ids    // 申请的经营类目（审核决定见 DecideApplicationReq.category_ids）
  10: optional list<string> license_images // 营业执照图片地址
}

struct Application {
  1: required i64 id
  2: required ApplicationInput input
  3: required string status              // draft / pending_review / approved / rejected
  4: optional string reject_reason
  5: required i32 version
  6: required i64 shop_id                // 审核通过（同事务建店）后为店铺 id，否则 0
  7: optional i64 submitted_at_ms
}

// 商家端提交审核：按申请人做归属校验；version 不一致返回 VERSION_MISMATCH（details.current_version）。
struct SubmitApplicationReq {
  1: required i64 id
  2: required i64 applicant_staff_id
  3: required i32 version
}

struct SaveApplicationReq {
  1: required i64 id
  2: required i32 version
  3: required ApplicationInput input
}

struct LicenseUpload {
  1: required i64 applicant_staff_id
  2: required string content_type
  3: required binary content
}
struct LicenseForStaff { 1: required i64 applicant_staff_id; 2: required string key }
struct LicenseForApplication { 1: required i64 application_id; 2: required string key; 3: required i32 version }
struct LicenseImage { 1: required string content_type; 2: required binary content }

// 运营审核决定：通过时同一事务建店（店名取申请的 shop_name）、申请人成为店主、落佣金方案与经营类目、建默认运费模板并发布 merchant.approved，
// 返回的申请带 shop_id；店名已被占用返回 SHOP_NAME_EXISTS 且申请保持 pending_review。驳回时写原因；version 防两名审核员重复处理。
struct DecideApplicationReq {
  1: required i64 application_id
  2: required bool approve
  3: optional i64 commission_plan_id
  4: required list<i64> category_ids
  5: optional string reject_reason
  6: required i32 version
}

struct ByIdReq { 1: required i64 id }
struct ByStaffReq { 1: required i64 applicant_staff_id }
struct Empty { }

struct Shop {
  1: required i64 id
  2: required i64 application_id
  3: required string name
  4: optional string logo_key
  5: required string status              // active / frozen / terminated
  6: required i64 commission_plan_id
  7: required i32 rating
}

struct SetShopStatusReq {
  1: required i64 id
  2: required string status              // active / frozen
}

struct ListShopsReq { 1: required i64 account_id }
struct ListShopsResp { 1: required list<Shop> items }

// 手机号由服务计算内容指纹并加密保存，密码由服务计算哈希。
struct CreateStaffAccountReq {
  1: required string phone
  2: required string password
  3: optional string name
}

struct AddShopStaffReq {
  1: required i64 shop_id
  2: required i64 account_id
  3: required string role                // operator / service / finance（店主只在审核通过建店时产生）
}

struct ShopStaff {
  1: required i64 shop_id
  2: required i64 account_id
  3: required string role
  4: optional string name
  5: optional string phone_masked
  6: optional i64 joined_at_ms
  7: optional i64 last_login_at_ms
  // 只在邀请未激活账号（尚未设置密码）的响应中出现一次：一次性激活码，72 小时有效，由网关交给通知服务发给员工。
  8: optional string activation_code
}

struct ListShopStaffReq { 1: required i64 shop_id }
struct ListShopStaffResp { 1: required list<ShopStaff> items }

struct SetShopCategoriesReq {
  1: required i64 shop_id
  2: required list<i64> category_ids
}

struct ShippingTemplateInput {
  1: required i64 shop_id
  2: required string charge_by           // quantity / weight
  3: required string rules               // JSON 首续规则
  4: required i64 free_threshold_cents
  5: required string excluded_regions    // JSON 不配送地区
  6: optional string name
}

struct ShippingTemplate {
  1: required i64 id
  2: required ShippingTemplateInput input
}

struct SaveShippingTemplateReq {
  1: optional i64 id                    // 0 / 缺省为新建
  2: required ShippingTemplateInput input
}

struct ListShippingTemplatesResp { 1: required list<ShippingTemplate> items }

// 店铺内单条记录（退货地址、运费模板）：按 shop_id 做归属校验，不属于该店返回 NOT_FOUND。
struct ShopItemReq {
  1: required i64 shop_id
  2: required i64 id
}

// ---------- 员工登录与权限（docs/platform/05 §1） ----------

struct LoginReq {
  1: required string phone
  2: required string password
}

struct StaffShop {
  1: required i64 shop_id
  2: required string name
  3: required string wordmark
  4: required string status              // active / frozen / terminated
  5: required string role
}

struct StaffProfile {
  1: required i64 id
  2: required string name
  3: required list<StaffShop> shops
}

struct StaffShopReq {
  1: required i64 account_id
  2: required i64 shop_id
}

// 员工在店铺内的当前角色与权限点；不是该店员工返回 PERMISSION_DENIED，店铺已清退返回 SHOP_TERMINATED（403）。
// 店铺冻结时只保留查看类（*.view）与订单、售后履约权限（orders.ship / reveal / export、aftersale.decide），shop.status 供网关提示。
struct StaffAccess {
  1: required string role
  2: required list<string> permissions
  3: required StaffShop shop
  4: required string staff_name          // 写入价格变更日志与库存流水的操作人
}

// ---------- 店铺设置（docs/platform/05 §10） ----------

struct ShopProfile {
  1: required i64 id
  2: required string name
  3: required string wordmark
  4: required string intro
  5: optional string logo_key
  6: optional string pending_name        // 改名待平台审核
  7: required i64 opened_at_ms
}

struct UpdateShopProfileReq {
  1: required i64 shop_id
  2: required string name
  3: required string intro
  4: optional string logo_key
}

struct ReturnAddress {
  1: required i64 id
  2: required string receiver
  3: required string phone
  4: required string region
  5: required string detail
  6: required bool is_default
}

struct SaveReturnAddressReq {
  1: required i64 shop_id
  2: optional i64 id                    // 缺省为新建
  3: required string receiver
  4: required string phone
  5: required string region
  6: required string detail
  7: required bool is_default
}

struct ListReturnAddressesResp { 1: required list<ReturnAddress> items }

// 邀请员工：新手机号创建未激活账号；未激活账号再次邀请会重新生成激活码（旧码作废），已在本店时按本次邀请设置角色。
// 已设置密码的账号直接加入店铺、不发激活码，已在本店返回 CONFLICT。
struct InviteStaffReq {
  1: required i64 shop_id
  2: required string phone
  3: required string name
  4: required string role                // operator / service / finance
  5: required i64 operator_account_id
}

// 员工用邀请时的激活码设置密码（至少 8 位），同时清除登录失败计数与锁定；激活码错误、过期或已使用返回 ACTIVATION_INVALID。
struct ActivateStaffReq {
  1: required string phone
  2: required string code
  3: required string password
}

struct SetStaffRoleReq {
  1: required i64 shop_id
  2: required i64 operator_account_id   // 操作人：须是本店店主，不能修改自己；店主的角色不能修改（CANNOT_CHANGE_OWNER）
  3: required i64 account_id
  4: required string role
}

struct RemoveStaffReq {
  1: required i64 shop_id
  2: required i64 operator_account_id   // 操作人：须是本店店主，不能移除自己；店主不能被移除（CANNOT_REMOVE_OWNER）
  3: required i64 account_id
}

// 运营分页：空 status 表示全部可见状态；入驻草稿不进入运营队列。
struct OpsPageReq {
  1: required i32 page
  2: required i32 page_size
  3: optional string status
  4: optional string q
}
struct ApplicationSummary {
  1: required i64 id
  2: required string entity_name
  3: required string entity_type
  4: required string shop_name
  5: required string status
  6: required i32 version
  7: required list<i64> category_ids
  8: optional i64 submitted_at_ms
}
struct OpsApplicationsResp {
  1: required list<ApplicationSummary> items
  2: required i64 total
}
struct OpsShopsResp {
  1: required list<Shop> items
  2: required i64 total
}

service MerchantService {
  string UploadLicense(1: LicenseUpload req)
  LicenseImage GetStaffLicense(1: LicenseForStaff req)
  LicenseImage GetApplicationLicense(1: LicenseForApplication req)
  Application CreateApplication(1: ApplicationInput req)
  Application SaveApplication(1: SaveApplicationReq req)
  Application SubmitApplication(1: SubmitApplicationReq req)
  Application DecideApplication(1: DecideApplicationReq req)
  Application GetCurrentApplication(1: ByStaffReq req)
  Shop GetShop(1: ByIdReq req)
  Empty SetShopStatus(1: SetShopStatusReq req)
  ListShopsResp ListShops(1: ListShopsReq req)
  i64 CreateStaffAccount(1: CreateStaffAccountReq req)
  Empty AddShopStaff(1: AddShopStaffReq req)
  ListShopStaffResp ListShopStaff(1: ListShopStaffReq req)
  Empty SetShopCategories(1: SetShopCategoriesReq req)
  ShippingTemplate SaveShippingTemplate(1: SaveShippingTemplateReq req)
  ShippingTemplate GetShippingTemplate(1: ByIdReq req)
  ListShippingTemplatesResp ListShippingTemplates(1: ByIdReq req)
  Empty DeleteShippingTemplate(1: ShopItemReq req)
  StaffProfile Login(1: LoginReq req)
  StaffProfile GetStaff(1: ByIdReq req)
  StaffAccess GetStaffAccess(1: StaffShopReq req)
  ShopProfile GetShopProfile(1: ByIdReq req)
  ShopProfile UpdateShopProfile(1: UpdateShopProfileReq req)
  ListReturnAddressesResp ListReturnAddresses(1: ByIdReq req)
  ReturnAddress SaveReturnAddress(1: SaveReturnAddressReq req)
  Empty DeleteReturnAddress(1: ShopItemReq req)
  ShopStaff InviteStaff(1: InviteStaffReq req)
  Empty ActivateStaff(1: ActivateStaffReq req)
  ShopStaff SetStaffRole(1: SetStaffRoleReq req)
  Empty RemoveStaff(1: RemoveStaffReq req)
  OpsApplicationsResp ListOpsApplications(1: OpsPageReq req)
  Application GetOpsApplication(1: ByIdReq req)
  OpsShopsResp ListOpsShops(1: OpsPageReq req)
}
