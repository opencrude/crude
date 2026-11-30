package app

import "crude/workspace"

// appLogger discards log lines in tests that do not inspect them.
type appLogger struct{}

func (l *appLogger) Info(tag, msg string, pairs ...any)  {}
func (l *appLogger) Warn(tag, msg string, pairs ...any)  {}
func (l *appLogger) Error(tag, msg string, pairs ...any) {}
func (l *appLogger) Debug(tag, msg string, pairs ...any) {}

// Ensure appLogger satisfies workspace.Logger.
var _ workspace.Logger = (*appLogger)(nil)
