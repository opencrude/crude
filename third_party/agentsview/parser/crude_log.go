// Crude: the readers' notices go to a logger that Crude chooses, because
// the standard logger writes to the terminal that Crude draws on.
// scripts/agentsview/crude.patch adds this file.

package parser

import (
	"io"
	"log"
	"sync/atomic"
)

var noticeLogger atomic.Pointer[log.Logger]

func init() { noticeLogger.Store(log.New(io.Discard, "", 0)) }

// SetNoticeOutput sends the readers' notices, such as a timestamp that no
// layout reads, to w. They are discarded until it is called.
func SetNoticeOutput(w io.Writer) {
	noticeLogger.Store(log.New(w, "agentsview: ", log.LstdFlags))
}

func logPrintf(format string, args ...any) {
	noticeLogger.Load().Printf(format, args...)
}
