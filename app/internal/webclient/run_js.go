package main

import (
	"context"

	"github.com/coder/websocket"

	"crude/app/internal/browsersession"
	"crude/app/internal/pagebridge"
	"crude/core/remotelink"
	"crude/internal/termstream"
)

func run() {
	pagebridge.Serve(func(ctx context.Context, s *browsersession.Session, options pagebridge.Options) (termstream.Close, error) {
		socket, _, err := websocket.Dial(ctx, options.URL, nil)
		if err != nil {
			return termstream.Close{}, err
		}
		return s.Run(ctx, remotelink.WebSocket(socket))
	})
}
