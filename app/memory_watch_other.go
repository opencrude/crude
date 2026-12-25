//go:build !linux

package app

import (
	"context"

	"crude/internal/logger"
)

func watchMemory(context.Context, *logger.ProcessLog) {}
