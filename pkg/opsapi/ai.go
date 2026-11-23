package opsapi

import "time"

type AIInput struct {
	MaxTokens                                                                        int
	ID                                                                               int64
	RequestID, Name, Role, Scene, Actor, Status, Tool, Label, Note, Prompt, Expected string
	Labels                                                                           []string
	Suite                                                                            int64
	From                                                                             *time.Time
	Offset, Limit                                                                    int
}
