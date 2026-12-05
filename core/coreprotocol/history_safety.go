package coreprotocol

import (
	"crude/workspace/livedoc"
)

const (
	HistorySafetyList    = "history.safety_list"
	HistorySafetyInspect = "history.safety_inspect"
	HistorySafetyChange  = "history.safety_change"
)

type HistorySafetyListRequest struct {
	Cursor string
	Limit  int
}

type HistorySafetyInspectRequest struct {
	Reference string
}

type HistorySafetyChangeRequest struct {
	Consent livedoc.HistorySafetyChangeRequest
}

type HistorySafetyReply struct {
	Page   livedoc.HistorySafetyPage
	Detail livedoc.HistorySafetyDetail
	Result livedoc.HistorySafetyChangeResult
}
