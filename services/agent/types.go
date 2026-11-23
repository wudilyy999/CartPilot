// Package agent 实现受平台事实、工具权限和用户确认约束的 Go 智能体运行时。
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	llm "github.com/Zesadv7/voyacart-agent/services/llm-gateway"
	"github.com/redis/go-redis/v9"
)

type Principal struct {
	ID                int64    `json:"id,string"`
	Role              string   `json:"role"`
	ShopID            int64    `json:"shop_id,string,omitempty"`
	Act               string   `json:"act"`
	Scopes            []string `json:"scopes"`
	BuyerSessionID    string   `json:"buyer_session_id,omitempty"`
	MerchantSessionID string   `json:"merchant_session_id,omitempty"`
}

func (p Principal) Key() string {
	return p.Role + ":" + strconv.FormatInt(p.ID, 10) + ":" + strconv.FormatInt(p.ShopID, 10)
}
func (p Principal) Has(scope string) bool {
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}
func (p Principal) Validate() error {
	if p.ID <= 0 || (p.Role != "buyer" && p.Role != "merchant") || (p.Role == "merchant" && p.ShopID <= 0) || (p.Role == "buyer" && p.ShopID != 0) || (p.Act != "user" && p.Act != "agent") {
		return errs.Unauthenticated
	}
	if !p.Has("assistant.use") {
		return errs.PermissionDenied
	}
	return nil
}

type PageContext struct {
	Page        string `json:"page"`
	ProductID   string `json:"product_id,omitempty"`
	OrderNo     string `json:"order_no,omitempty"`
	AftersaleNo string `json:"as_no,omitempty"`
	Query       string `json:"query,omitempty"`
}
type Conversation struct {
	ID        int64     `json:"id,string"`
	Title     string    `json:"title"`
	Preview   string    `json:"preview"`
	UpdatedAt time.Time `json:"updated_at"`
}
type Message struct {
	ID        int64             `json:"id,string"`
	Role      string            `json:"role"`
	Content   string            `json:"content"`
	CreatedAt time.Time         `json:"created_at"`
	RunID     int64             `json:"-"`
	Tools     []json.RawMessage `json:"tools,omitempty"`
	Products  json.RawMessage   `json:"products,omitempty"`
	Cards     []json.RawMessage `json:"cards,omitempty"`
	Proposals []Proposal        `json:"proposals,omitempty"`
	RunStatus string            `json:"run_status,omitempty"`
}
type Run struct {
	ID             int64       `json:"run_id,string"`
	ConversationID int64       `json:"conversation_id,string"`
	MessageID      int64       `json:"message_id,string"`
	UserMessageID  int64       `json:"user_message_id,string"`
	Status         string      `json:"status"`
	Principal      Principal   `json:"-"`
	Context        PageContext `json:"-"`
	Fence          int64       `json:"-"`
	Cancel         bool        `json:"-"`
}
type Event struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}
type Card struct {
	Kind       string    `json:"kind"`
	Source     string    `json:"source"`
	VerifiedAt time.Time `json:"verified_at"`
}
type ToolResult struct {
	Data       json.RawMessage `json:"data"`
	Source     string          `json:"source"`
	VerifiedAt time.Time       `json:"verified_at"`
	Card       json.RawMessage `json:"card,omitempty"`
	Products   json.RawMessage `json:"products,omitempty"`
}
type Preview struct {
	Payload    json.RawMessage `json:"payload"`
	Snapshot   json.RawMessage `json:"snapshot"`
	Title      string          `json:"title"`
	Lines      json.RawMessage `json:"lines"`
	Effect     string          `json:"effect"`
	Source     string          `json:"source"`
	VerifiedAt time.Time       `json:"verified_at"`
}
type Proposal struct {
	ID             int64           `json:"id,string"`
	ConversationID int64           `json:"conversation_id,string"`
	RunID          int64           `json:"run_id,string"`
	Kind           string          `json:"kind"`
	Title          string          `json:"title"`
	Lines          json.RawMessage `json:"lines"`
	Effect         string          `json:"effect"`
	Rationale      string          `json:"rationale"`
	Status         string          `json:"status"`
	Version        int64           `json:"version"`
	ExpiresAt      time.Time       `json:"expires_at"`
	Fingerprint    string          `json:"-"`
	Payload        json.RawMessage `json:"-"`
	Snapshot       json.RawMessage `json:"-"`
	Result         json.RawMessage `json:"result,omitempty"`
	Diff           json.RawMessage `json:"diff,omitempty"`
	Owner          string          `json:"-"`
	DecidedVersion int64           `json:"-"`
	Decision       string          `json:"-"`
	Scope          string          `json:"-"`
}

// Outcome 由领域服务返回。Execute 必须在同一领域事务内核对 Fingerprint 对应快照、记幂等账本并执行。
// processing/not_found 仅供查询；不允许 agent 对未知结果再次执行。
type Outcome struct {
	Status string          `json:"status"`
	Result json.RawMessage `json:"result,omitempty"`
	Diff   json.RawMessage `json:"diff,omitempty"`
}
type Authority struct {
	Principal Principal `json:"principal"`
	RunID     string    `json:"run_id"`
	Token     string    `json:"-"`
}
type Execution struct {
	ProposalID  string          `json:"idempotency_key"`
	Kind        string          `json:"kind"`
	Payload     json.RawMessage `json:"payload"`
	Snapshot    json.RawMessage `json:"snapshot"`
	Fingerprint string          `json:"snapshot_fingerprint"`
}
type Commerce interface {
	Read(context.Context, Authority, string, json.RawMessage) (ToolResult, error)
	Preview(context.Context, Authority, string, json.RawMessage) (Preview, error)
	Execute(context.Context, Authority, Execution) (Outcome, error)
	Lookup(ctx context.Context, owner, kind, key string) (Outcome, error)
}
type Delegator interface {
	Issue(context.Context, Principal, string, time.Duration) (string, error)
}
type Model interface {
	Stream(context.Context, llm.Request, func(llm.Chunk) error) (*llm.Usage, error)
}
type IDs interface{ Next() (int64, error) }
type Service struct {
	DB         *sql.DB
	Redis      redis.UniversalClient
	Prefix     string
	IDs        IDs
	Commerce   Commerce
	Delegator  Delegator
	Model      Model
	Notifier   Notifier // 仅 trigger 角色投递托管提醒时使用
	QueueLimit int
	checkWake  chan struct{}
}

func New(db *sql.DB, r redis.UniversalClient, prefix string, ids IDs, commerce Commerce, delegator Delegator, model Model) *Service {
	return &Service{DB: db, Redis: r, Prefix: prefix, IDs: ids, Commerce: commerce, Delegator: delegator, Model: model, QueueLimit: 200, checkWake: make(chan struct{}, 1)}
}

var LeaseLost = errs.New(409, "RUN_LEASE_LOST", "运行租约已失效")
var ToolUnavailable = errs.New(503, "TOOL_UNAVAILABLE", "平台工具尚未接入或不可用")

func fingerprint(parts ...json.RawMessage) (string, error) {
	h := sha256.New()
	for _, b := range parts {
		var v any
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err := d.Decode(&v); err != nil {
			return "", err
		}
		c, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%d:", len(c))
		h.Write(c)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
