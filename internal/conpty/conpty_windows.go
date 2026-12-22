// Package conpty owns Windows pseudoconsole pipe and process creation.
package conpty

import (
	"fmt"
	"io"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Console owns the pseudoconsole handle. Its caller owns the two pipes and
// must keep draining Output during Close, then close both pipes.
type Console struct {
	Input, Output *os.File
	handle        windows.Handle
	once          sync.Once
}

// Open creates a pseudoconsole and its non-inheritable host pipes.
func Open(cols, rows int) (*Console, error) {
	var inReader, inWriter, outReader, outWriter windows.Handle
	if err := windows.CreatePipe(&inReader, &inWriter, nil, 0); err != nil {
		return nil, fmt.Errorf("create ConPTY input pipe: %w", err)
	}
	defer func() { _ = windows.CloseHandle(inReader) }()
	if err := windows.CreatePipe(&outReader, &outWriter, nil, 0); err != nil {
		_ = windows.CloseHandle(inWriter)
		return nil, fmt.Errorf("create ConPTY output pipe: %w", err)
	}
	defer func() { _ = windows.CloseHandle(outWriter) }()
	var h windows.Handle
	if err := windows.CreatePseudoConsole(windows.Coord{X: int16(cols), Y: int16(rows)}, inReader, outWriter, 0, &h); err != nil {
		_ = windows.CloseHandle(inWriter)
		_ = windows.CloseHandle(outReader)
		return nil, fmt.Errorf("create ConPTY: %w", err)
	}
	return &Console{
		Input:  os.NewFile(uintptr(inWriter), "conpty-input"),
		Output: os.NewFile(uintptr(outReader), "conpty-output"),
		handle: h,
	}, nil
}

// Process describes an exact Windows launch. The caller quotes CommandLine
// for its executable. A nil Environment inherits; an empty one does not.
type Process struct {
	Application, CommandLine, Directory string
	Environment                         []string
	Suspended                           bool
}

// Start creates the child with ConPTY's standard streams, never with the
// host's redirected streams. The caller owns both returned process handles
// and, for a suspended start, admits the process to its job before resuming.
func (c *Console) Start(spec Process) (windows.ProcessInformation, error) {
	var info windows.ProcessInformation
	line, err := windows.UTF16PtrFromString(spec.CommandLine)
	if err != nil {
		return info, fmt.Errorf("encode ConPTY command line: %w", err)
	}
	app, err := optionalString(spec.Application)
	if err != nil {
		return info, fmt.Errorf("encode ConPTY application: %w", err)
	}
	dir, err := optionalString(spec.Directory)
	if err != nil {
		return info, fmt.Errorf("encode ConPTY working directory: %w", err)
	}
	env, err := EnvironmentBlock(spec.Environment)
	if err != nil {
		return info, fmt.Errorf("encode ConPTY environment: %w", err)
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return info, fmt.Errorf("create ConPTY attributes: %w", err)
	}
	defer attrs.Delete()
	// This attribute takes the HPCON value, not a pointer to it. Reinterpret
	// the handle bits without a uintptr-to-Go-pointer conversion.
	h := c.handle
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&h)), unsafe.Sizeof(h)); err != nil {
		return info, fmt.Errorf("set ConPTY attribute: %w", err)
	}
	startup := windows.StartupInfoEx{
		Cb: uint32(unsafe.Sizeof(windows.StartupInfoEx{})), Flags: windows.STARTF_USESTDHANDLES,
		StdInput: windows.InvalidHandle, StdOutput: windows.InvalidHandle, StdErr: windows.InvalidHandle, ProcThreadAttributeList: attrs.List()}
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if spec.Suspended {
		flags |= windows.CREATE_SUSPENDED
	}
	if err := windows.CreateProcess(app, line, nil, nil, false, flags, env, dir, &startup.StartupInfo, &info); err != nil {
		return info, fmt.Errorf("start ConPTY process: %w", err)
	}
	return info, nil
}

// Resize changes the native grid. The caller must order it before Close.
func (c *Console) Resize(cols, rows int) error {
	return windows.ResizePseudoConsole(c.handle, windows.Coord{X: int16(cols), Y: int16(rows)})
}

// Close ends the pseudoconsole once. Keep an output reader running until EOF;
// older Windows can wait for that reader to consume the final output.
func (c *Console) Close() { c.once.Do(func() { windows.ClosePseudoConsole(c.handle) }) }

// CloseAndDrain closes a console that has no active output consumer. Use it
// for failed startup and explicit removal, not when final bytes must be shown.
func CloseAndDrain(output *os.File, closeConsole func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.Discard, output)
	}()
	closeConsole()
	<-done
	_ = output.Close()
}

func optionalString(value string) (*uint16, error) {
	if value == "" {
		return nil, nil
	}
	return windows.UTF16PtrFromString(value)
}

// EnvironmentBlock encodes a Windows process environment. Nil inherits the
// parent environment; an empty slice starts with no environment variables.
func EnvironmentBlock(env []string) (*uint16, error) {
	if env == nil {
		return nil, nil
	}
	if len(env) == 0 {
		block := [2]uint16{}
		return &block[0], nil
	}
	var block []uint16
	for _, entry := range env {
		chars, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, err
		}
		block = append(block, chars...)
	}
	block = append(block, 0)
	return &block[0], nil
}
