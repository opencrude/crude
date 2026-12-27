package coreprotocol

// Clean room methods: the workspace folder's clean room, a copy of the folder
// in an isolated virtual machine whose agents Crude drives over ACP.
const (
	// CleanRoomStatus reads whether this computer can run clean rooms and
	// the state of the folder's clean room.
	CleanRoomStatus = "clean_room.status"
	// CleanRoomReview asks the clean room for its changes and checks each
	// one against the folder.
	CleanRoomReview = "clean_room.review"
	// CleanRoomApply brings back the changes of a review.
	CleanRoomApply = "clean_room.apply"
	// CleanRoomDiscard deletes the folder's clean room with its changes.
	CleanRoomDiscard = "clean_room.discard"
)

// CleanRoomStatusResult is the state of the folder's clean room.
type CleanRoomStatusResult struct {
	// Unavailable says why this computer cannot run clean rooms.
	Unavailable string `json:"unavailable,omitempty"`
	// State is missing, running or stopped.
	State string `json:"state"`
	// Network is the network setting that the clean room was made with:
	// off, registries or open. Empty when the folder has no clean room.
	Network   string `json:"network,omitempty"`
	AuditPath string `json:"audit_path,omitempty"`
}

// CleanRoomChangeView is one change of a clean room review.
type CleanRoomChangeView struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	Added     int    `json:"added,omitempty"`
	Removed   int    `json:"removed,omitempty"`
	Binary    bool   `json:"binary,omitempty"`
	Conflict  string `json:"conflict,omitempty"`
	Sensitive string `json:"sensitive,omitempty"`
	Diff      string `json:"diff,omitempty"`
	// DiffOmitted reports a diff too long to send.
	DiffOmitted bool `json:"diff_omitted,omitempty"`
}

// CleanRoomSkippedView is a changed path that the clean room did not send.
type CleanRoomSkippedView struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// CleanRoomReviewResult is the clean room's changes, checked against the
// folder.
type CleanRoomReviewResult struct {
	ID      string                 `json:"id"`
	Changes []CleanRoomChangeView  `json:"changes"`
	Skipped []CleanRoomSkippedView `json:"skipped,omitempty"`
}

// CleanRoomApplyRequest brings back a review's changes. Sensitive includes
// the changes to files that the computer runs or reads by itself.
type CleanRoomApplyRequest struct {
	ReviewID  string `json:"review_id"`
	Sensitive bool   `json:"sensitive,omitempty"`
}

// CleanRoomApplyResult reports the changes that came back.
type CleanRoomApplyResult struct {
	Written  int      `json:"written,omitempty"`
	Removed  int      `json:"removed,omitempty"`
	LeftOut  []string `json:"left_out,omitempty"`
	Snapshot string   `json:"snapshot,omitempty"`
	Backup   string   `json:"backup,omitempty"`
}
