package opsapi

type CategoryAttribute struct {
	Name       string   `json:"name"`
	InputType  string   `json:"input_type"`
	Options    []string `json:"options,omitempty"`
	Required   bool     `json:"required"`
	Filterable *bool    `json:"filterable,omitempty"`
}

type CategoryChange struct {
	ID         int64
	RequestID  string
	Name       string
	Rate       *int
	Attributes []CategoryAttribute
}
