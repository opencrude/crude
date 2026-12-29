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
	inWriter, inReader, err := hostPipe(true)
	if err != nil {
		return nil, fmt.Errorf("create ConPTY input pipe: %w", err)
	}
	defer func() { _ = windows.CloseHandle(inReader) }()
	outReader, outWriter, err := hostPipe(false)
	if err != nil {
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

// hostPipe returns the asynchronous host end of a new one-way pipe, which
// reads or writes, and the synchronous end for ConPTY. A synchronous host end would
// hold one thread for each silent terminal. Windows cancels a request on the
// thread that started it, so such a thread can also stop an unrelated close
// for as long as the terminal is silent. As in Windows Terminal, the pipe has
// no name: no other process can find or open it.
func hostPipe(writes bool) (host, console windows.Handle, err error) {
	const quota = 4096 // The size that CreatePipe gives.
	hostAccess, consoleAccess := uint32(windows.GENERIC_READ|windows.FILE_WRITE_ATTRIBUTES), uint32(windows.GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES)
	hostShare, consoleShare := uint32(windows.FILE_SHARE_WRITE), uint32(windows.FILE_SHARE_READ)
	if writes {
		hostAccess, consoleAccess = windows.GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES, windows.GENERIC_READ|windows.FILE_WRITE_ATTRIBUTES
		hostShare, consoleShare = consoleShare, hostShare
	}
	pipes, err := pipeDevice()
	if err != nil {
		return 0, 0, err
	}
	var status windows.IO_STATUS_BLOCK
	attributes := windows.OBJECT_ATTRIBUTES{RootDirectory: pipes, ObjectName: &windows.NTUnicodeString{}, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	timeout := int64(-10_000_000) // One second. No client ever waits for this pipe.
	if err := windows.NtCreateNamedPipeFile(&host, windows.SYNCHRONIZE|hostAccess, &attributes, &status, hostShare,
		windows.FILE_CREATE, 0, windows.FILE_PIPE_BYTE_STREAM_TYPE, windows.FILE_PIPE_BYTE_STREAM_MODE,
		windows.FILE_PIPE_QUEUE_OPERATION, 1, quota, quota, &timeout); err != nil {
		return 0, 0, err
	}
	attributes.RootDirectory = host
	if err := windows.NtCreateFile(&console, windows.SYNCHRONIZE|consoleAccess, &attributes, &status, nil, 0, consoleShare,
		windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0); err != nil {
		_ = windows.CloseHandle(host)
		return 0, 0, err
	}
	return host, console, nil
}

// pipeDevice keeps one handle to the pipe driver for the process.
var pipeDevice = sync.OnceValues(func() (device windows.Handle, err error) {
	name, err := windows.NewNTUnicodeString(`\Device\NamedPipe\`)
	if err != nil {
		return 0, err
	}
	var status windows.IO_STATUS_BLOCK
	attributes := windows.OBJECT_ATTRIBUTES{ObjectName: name}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	err = windows.NtCreateFile(&device, windows.SYNCHRONIZE|windows.GENERIC_READ, &attributes, &status, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN, windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return device, err
})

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
