package opsapi

import "time"

type RiskInput struct {
	ID, Kind, Value, Reason, EventID, Type string
	Expires                                *time.Time
	Threshold                              int
	Enabled                                *bool
	Offset, Limit                          int
}
