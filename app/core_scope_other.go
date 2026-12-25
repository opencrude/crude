//go:build !linux

package app

import "context"

func ownScope(context.Context) (string, error) { return "", nil }
