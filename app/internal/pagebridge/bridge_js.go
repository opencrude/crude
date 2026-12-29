// Package pagebridge binds a browser session to the page: it publishes
// globalThis.crudeClient, which the page drives, and sends what the session
// learns to the page's on(type, data) callback.
package pagebridge

import (
	"context"
	"errors"
	"syscall/js"

	"crude/app/internal/browsersession"
	"crude/core/coreprotocol"
	"crude/core/remotelink"
	"crude/internal/termstream"
)

// All closed handles share one inert function for the lifetime of the page.
// A Function constructor would require unsafe-eval under the page policy.
var closedMethod = js.FuncOf(func(js.Value, []js.Value) any { return nil })

// Options are the connection that the page asks for.
type Options struct {
	// URL is the core's address: the socket of a hosted shell, or the page
	// that serves a shell in the browser.
	URL string
	// Device is the paired device's ID, empty before it pairs.
	Device string
	browsersession.Config
}

// Runner runs one session until it ends.
type Runner func(context.Context, *browsersession.Session, Options) (termstream.Close, error)

// Serve publishes the client and waits; the page drives it. A session of the
// page runs in run.
func Serve(run Runner) {
	connect := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) != 1 || args[0].Type() != js.TypeObject {
			panic("crudeClient.connect takes one options object")
		}
		return connectFromPage(args[0], run)
	})
	client := js.Global().Get("Object").New()
	client.Set("connect", connect)
	client.Set("hostIdentity", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) != 1 || args[0].Type() != js.TypeString {
			return nil
		}
		return hostIdentity(args[0].String())
	}))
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

func (p pageEvents) Terminal(b []byte) { p.send("output", bytesToJS(b)) }

// Reply is never called: the session sends replies itself.
func (p pageEvents) Reply([]byte) {}

func (p pageEvents) Graphics(c browsersession.GraphicsChange) {
	switch c.Kind {
	case browsersession.ChangeImage:
		p.send("image", map[string]any{"id": c.ID, "format": c.Format, "width": c.Width, "height": c.Height, "data": bytesToJS(c.Data)})
	case browsersession.ChangePlace:
		p.send("place", map[string]any{
			"id": c.ID, "placement": c.Placement, "cols": c.Cols, "rows": c.Rows,
			"x": c.SourceX, "y": c.SourceY, "width": c.SourceWidth, "height": c.SourceHeight,
		})
	case browsersession.ChangeDelete:
		p.send("delete", map[string]any{"id": c.ID, "keepImage": c.KeepImage})
	}
}

func (p pageEvents) Clipboard(text string) { p.send("clipboard", text) }
func (p pageEvents) Drop(fields string)    { p.send("drop", fields) }

// A link preview and a handshake must show the same symbols for the same pin.
func hostIdentity(pin string) map[string]any {
	return map[string]any{"core": pin, "hostEmoji": remotelink.HostEmoji(pin)}
}

func (p pageEvents) Pairing(c remotelink.Comparison) {
	sas := c.SAS
	symbols, names := make([]any, len(sas)), make([]any, len(sas))
	for i, e := range sas {
		symbols[i], names[i] = e.Symbol, e.Name
	}
	data := hostIdentity(c.HostFingerprint)
	data["symbols"], data["names"] = symbols, names
	p.send("pairing", data)
}

func (p pageEvents) Paired(seed []byte, core, device string) {
	p.send("paired", map[string]any{"seed": bytesToJS(seed), "core": core, "device": device})
}

func (p pageEvents) Connected() { p.send("connected", js.Null()) }

func (p pageEvents) Notify(n termstream.Notification) {
	p.send("notify", map[string]any{"key": n.Key, "title": n.Title, "body": n.Body, "quiet": n.Quiet, "silent": n.Silent})
}

func (p pageEvents) Withdraw(key string) { p.send("withdraw", key) }

func (p pageEvents) Keyboard(mode byte) { p.send("keyboard", int(mode)) }

func (p pageEvents) PickFiles(cell termstream.Cell) {
	p.send("pick", map[string]any{"x": cell.X, "y": cell.Y})
}

func (p pageEvents) Ahead(rows termstream.Ahead) {
	for _, part := range termstream.EncodeAhead(rows) {
		p.send("ahead", string(part))
	}
}

func (p pageEvents) Touch(state termstream.Touch) {
	p.send("touch", string(termstream.EncodeTouch(state)))
}

func (p pageEvents) RunOn(choice string) { p.send("run-on", choice) }

// Sound drives the page's microphone and speakers (audio.js).
func (p pageEvents) Sound(payload []byte) { p.send("sound", bytesToJS(payload)) }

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

func connectFromPage(options js.Value, run Runner) js.Value {
	events := pageEvents{on: options.Get("on")}
	if events.on.Type() != js.TypeFunction {
		panic("crudeClient.connect needs an on(type, data) callback")
	}
	config := browsersession.Config{
		Pair: options.Get("pair").Truthy(),
		Size: sizeFromJS(options), Resume: options.Get("resume").Truthy(),
		Call: string(bytesFromJS(options.Get("call"))),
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
	connection := Options{URL: options.Get("url").String(), Config: config}
	if device := options.Get("device"); device.Type() == js.TypeString {
		connection.Device = device.String()
	}
	s := browsersession.New(config, events)
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		defer cancel()
		end, err := run(ctx, s, connection)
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
			s.Input(bytesFromJS(args[0]))
		}
	})
	method("resize", func(args []js.Value) {
		if len(args) == 1 {
			s.Resize(sizeFromJS(args[0]))
		}
	})
	method("event", func(args []js.Value) {
		if len(args) == 2 {
			s.Event(termstream.Event{Kind: args[0].String(), Key: args[1].String()})
		}
	})
	// audio carries one period of the page's sound devices.
	method("audio", func(args []js.Value) {
		if len(args) == 1 {
			s.Audio(bytesFromJS(args[0]))
		}
	})
	method("answer", func(args []js.Value) {
		if len(args) == 1 {
			s.Answer(args[0].Truthy())
		}
	})
	// The page calls close once it is done with the handle, also after a
	// "closed" event. That frees the handle's functions; the handle keeps a
	// do-nothing function in their place, because a late button press that
	// calls a released function would stop the whole client.
	method("close", func([]js.Value) {
		s.Close()
		cancel()
		for _, name := range []string{"input", "resize", "event", "audio", "answer", "close"} {
			handle.Set(name, closedMethod)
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
	case coreprotocol.OtherBuild(err):
		// The core was updated. The page has the old shell.
		return map[string]any{"reason": termstream.CloseVersion, "message": ""}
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
