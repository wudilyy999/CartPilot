package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func (s *Service) HandleEvent(ctx context.Context, event mq.Envelope) error {
	status := map[string]string{"merchant.approved": "active", "merchant.frozen": "frozen", "merchant.unfrozen": "active"}[event.EventType]
	if status == "" {
		return fmt.Errorf("%w: 不支持的商品事件 %s", mq.ErrPermanent, event.EventType)
	}
	var data struct {
		ShopID       string `json:"shop_id"`
		OwnerID      string `json:"owner_id"`
		ShopName     string `json:"shop_name"`
		Wordmark     string `json:"wordmark"`
		StateVersion int64  `json:"state_version"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return fmt.Errorf("%w: %v", mq.ErrPermanent, err)
	}
	shopID, err := strconv.ParseInt(data.ShopID, 10, 64)
	if err != nil || shopID <= 0 {
		return fmt.Errorf("%w: 店铺ID不合法", mq.ErrPermanent)
	}
	if data.StateVersion == 0 {
		if event.EventType == "merchant.approved" {
			return nil
		}
		_, err := s.db.ExecContext(ctx, `UPDATE shop SET status=? WHERE id=? AND state_version=0`, status, shopID)
		return err
	}
	ownerID, err := strconv.ParseInt(data.OwnerID, 10, 64)
	if err != nil || ownerID <= 0 || data.ShopName == "" || data.StateVersion < 1 {
		return fmt.Errorf("%w: 店铺快照缺少店主、名称或版本", mq.ErrPermanent)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO shop(id, owner_id, name, wordmark, status, state_version, opened_at)
	VALUES (?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3)) AS incoming
	ON DUPLICATE KEY UPDATE status=IF(incoming.state_version>shop.state_version,incoming.status,shop.status),
	state_version=GREATEST(incoming.state_version,shop.state_version)`,
		shopID, ownerID, data.ShopName, data.Wordmark, status, data.StateVersion)
	return err
}
