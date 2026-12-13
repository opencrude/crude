package main

import (
	"context"
	"errors"
	"syscall/js"

	"github.com/coder/websocket"

	"crude/core/remotelink"
	"crude/internal/termstream"
)

// run publishes the client on globalThis.crudeClient and waits; the page
// drives it from crude.js.
func run() {
	connect := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) != 1 || args[0].Type() != js.TypeObject {
			panic("crudeClient.connect takes one options object")
		}
		return connectFromPage(args[0])
	})
	client := js.Global().Get("Object").New()
	client.Set("connect", connect)
	client.Set("streamVersion", termstream.Version)
	js.Global().Set("crudeClient", client)
	if ready := js.Global().Get("crudeClientReady"); ready.Type() == js.TypeFunction {
		ready.Invoke()
	}
	select {}
}

// pageEvents forwards session events to the page's on(type, data) callback.
type pageEvents struct{ on js.Value }

func (p pageEvents) send(kind string, data any) { p.on.Invoke(kind, data) }

func bytesToJS(b []byte) js.Value {
	array := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(array, b)
	return array
}

func bytesFromJS(v js.Value) []byte {
	if v.Type() == js.TypeString {
		return []byte(v.String())
	}
	if v.Type() != js.TypeObject || !v.InstanceOf(js.Global().Get("Uint8Array")) {
		return nil
	}
	b := make([]byte, v.Get("length").Int())
	js.CopyBytesToGo(b, v)
	return b
}

func (p pageEvents) terminal(b []byte) { p.send("output", bytesToJS(b)) }

// reply is never called: the session sends replies itself.
func (p pageEvents) reply([]byte) {}

func (p pageEvents) graphics(c graphicsChange) {
	switch c.kind {
	case changeImage:
		p.send("image", map[string]any{"id": c.id, "format": c.format, "width": c.width, "height": c.height, "data": bytesToJS(c.data)})
	case changePlace:
		p.send("place", map[string]any{
			"id": c.id, "placement": c.placement, "cols": c.cols, "rows": c.rows,
			"x": c.sourceX, "y": c.sourceY, "width": c.sourceWidth, "height": c.sourceHeight,
		})
	case changeDelete:
		p.send("delete", map[string]any{"id": c.id, "keepImage": c.keepImage})
	}
}

func (p pageEvents) clipboard(text string) { p.send("clipboard", text) }

func (p pageEvents) pairing(sas remotelink.SAS) {
	symbols, names := make([]any, len(sas)), make([]any, len(sas))
	for i, e := range sas {
		symbols[i], names[i] = e.Symbol, e.Name
	}
	p.send("pairing", map[string]any{"symbols": symbols, "names": names})
}

func (p pageEvents) paired(seed []byte, core, device string) {
	p.send("paired", map[string]any{"seed": bytesToJS(seed), "core": core, "device": device})
}

func (p pageEvents) connected() { p.send("connected", js.Null()) }

func (p pageEvents) notify(n termstream.Notification) {
	p.send("notify", map[string]any{"key": n.Key, "title": n.Title, "body": n.Body, "quiet": n.Quiet, "silent": n.Silent})
}

func (p pageEvents) withdraw(key string) { p.send("withdraw", key) }

func sizeFromJS(o js.Value) termstream.Size {
	number := func(name string) int {
		v := o.Get(name)
		if v.Type() != js.TypeNumber {
			return 0
		}
		return v.Int()
	}
	return termstream.Size{Cols: number("cols"), Rows: number("rows"), Width: number("width"), Height: number("height")}
}

func connectFromPage(options js.Value) js.Value {
	events := pageEvents{on: options.Get("on")}
	if events.on.Type() != js.TypeFunction {
		panic("crudeClient.connect needs an on(type, data) callback")
	}
	config := sessionConfig{
		Pair: options.Get("pair").Truthy(),
		Size: sizeFromJS(options),
	}
	if seed := options.Get("seed"); seed.Truthy() {
		config.Seed = bytesFromJS(seed)
	}
	if core := options.Get("core"); core.Type() == js.TypeString {
		config.CoreFingerprint = core.String()
	}
	if name := options.Get("name"); name.Type() == js.TypeString {
		config.DeviceName = name.String()
	}
	url := options.Get("url").String()
	s := newSession(config, events)
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		defer cancel()
		socket, _, err := websocket.Dial(ctx, url, nil)
		var end termstream.Close
		if err == nil {
			end, err = s.run(ctx, remotelink.WebSocket(socket))
		}
		events.send("closed", closeToJS(end, err))
	}()

	handle := js.Global().Get("Object").New()
	var funcs []js.Func
	method := func(name string, fn func(args []js.Value)) {
		f := js.FuncOf(func(_ js.Value, args []js.Value) any {
			fn(args)
			return nil
		})
		funcs = append(funcs, f)
		handle.Set(name, f)
	}
	method("input", func(args []js.Value) {
		if len(args) == 1 {
			s.input(bytesFromJS(args[0]))
		}
	})
	method("resize", func(args []js.Value) {
		if len(args) == 1 {
			s.resize(sizeFromJS(args[0]))
		}
	})
	method("event", func(args []js.Value) {
		if len(args) == 2 {
			s.event(termstream.Event{Kind: args[0].String(), Key: args[1].String()})
		}
	})
	method("answer", func(args []js.Value) {
		if len(args) == 1 {
			s.answer(args[0].Truthy())
		}
	})
	// The page calls close once it is done with the handle, also after a
	// "closed" event. That frees the handle's functions; the handle keeps a
	// do-nothing function in their place, because a late button press that
	// calls a released function would stop the whole client.
	method("close", func([]js.Value) {
		s.close()
		cancel()
		noop := js.Global().Get("Function").New()
		for _, name := range []string{"input", "resize", "event", "answer", "close"} {
			handle.Set(name, noop)
		}
		for _, f := range funcs {
			f.Release()
		}
	})
	return handle
}

// closeToJS describes how a session ended, for the page to choose its words
// and whether to connect again.
func closeToJS(end termstream.Close, err error) map[string]any {
	if err == nil {
		return map[string]any{"reason": end.Reason, "message": end.Message}
	}
	var refused *remotelink.RefusedError
	switch {
	case errors.As(err, &refused):
		return map[string]any{"reason": "refused", "code": refused.Code, "message": refused.Message}
	case errors.Is(err, remotelink.ErrCoreIdentity):
		return map[string]any{"reason": "identity", "message": err.Error()}
	case errors.Is(err, remotelink.ErrPairingMismatch):
		return map[string]any{"reason": "mismatch", "message": err.Error()}
	case errors.Is(err, context.Canceled):
		return map[string]any{"reason": "closed", "message": ""}
	}
	return map[string]any{"reason": "network", "message": err.Error()}
}
