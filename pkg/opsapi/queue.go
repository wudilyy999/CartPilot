package opsapi

type QueueRequest struct {
	Status    string
	Topic     string
	Limit     int
	Offset    int
	ID        int64
	RequestID string
	Reason    string
	Review    bool
}

type Rows struct {
	Items []map[string]any `json:"items"`
	Total int64            `json:"total"`
}

// 评价原投递标识仅供两个服务之间调用专用 RPC，网关不向浏览器返回。
type ReviewDelivery struct {
	EventID   string `json:"event_id"`
	MessageID string `json:"message_id"`
}
type QueueResolution struct {
	Status string          `json:"status,omitempty"`
	Review *ReviewDelivery `json:"review_delivery,omitempty"`
}
