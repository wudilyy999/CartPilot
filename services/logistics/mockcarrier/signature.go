// Package mockcarrier 定义本地模拟承运商的轨迹签名载荷。
package mockcarrier

import (
	"encoding/json"

	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
)

func Message(req *logistics.ReportEventsReq) ([]byte, error) {
	return json.Marshal(struct {
		Kind        string                       `json:"kind"`
		Carrier     string                       `json:"carrier"`
		WaybillNo   string                       `json:"waybill_no"`
		TimestampMS int64                        `json:"timestamp_ms"`
		Events      []*logistics.TrackEventInput `json:"events"`
	}{"voyacart.carriermock.tracking.v1", req.Carrier, req.WaybillNo, req.GetTimestampMs(), req.Events})
}
