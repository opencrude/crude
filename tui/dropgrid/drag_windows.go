//go:build windows && cgo

package dropgrid

/*
#cgo LDFLAGS: -lshell32 -luuid
#define COBJMACROS
#include <windows.h>
#include <shlobj.h>
#include <shlguid.h>

// Sample only during an existing Crude pointer capture. The terminal may
// stop reporting cell motion at its edge. No hooks or access to its process.
static HWND sourceWindow(void) {
    HWND w = GetForegroundWindow();
    WCHAR name[64];
    if (!w || !GetClassNameW(w, name, 64) ||
        wcscmp(name, L"CASCADIA_HOSTING_WINDOW_CLASS")) return NULL;
    return w;
}

static int dragPosition(HWND w) {
    RECT rect;
    POINT pt;
    if (GetForegroundWindow() != w || !GetWindowRect(w, &rect) ||
        !GetCursorPos(&pt) || (GetAsyncKeyState(VK_ESCAPE) & 0x8000)) return -1;
    return (PtInRect(&rect, pt) ? 0 : 1) |
           ((GetAsyncKeyState(VK_LBUTTON) & 0x8000) ? 2 : 0);
}

// The shell supplies the data object, including Unicode CF_HDROP. Only
// offer COPY. A receiver must never be able to request source deletion.
typedef struct {
    IDropSource iface;
    LONG refs;
    HANDLE stop;
} dragSource;
static HRESULT STDMETHODCALLTYPE dragQI(IDropSource *self, REFIID iid, void **out) {
    *out = NULL;
    if (!IsEqualIID(iid, &IID_IUnknown) && !IsEqualIID(iid, &IID_IDropSource))
        return E_NOINTERFACE;
    *out = self;
    IDropSource_AddRef(self);
    return S_OK;
}
static ULONG STDMETHODCALLTYPE dragAdd(IDropSource *self) {
    return InterlockedIncrement(&((dragSource*)self)->refs);
}
static ULONG STDMETHODCALLTYPE dragRelease(IDropSource *self) {
    dragSource *s = (dragSource*)self;
    LONG refs = InterlockedDecrement(&s->refs);
    if (!refs) CoTaskMemFree(s);
    return refs;
}
static HRESULT STDMETHODCALLTYPE dragContinue(IDropSource *self, BOOL escape, DWORD keys) {
    if (escape || (GetAsyncKeyState(VK_ESCAPE) & 0x8000) ||
        WaitForSingleObject(((dragSource*)self)->stop, 0) != WAIT_TIMEOUT)
        return DRAGDROP_S_CANCEL;
    return (GetAsyncKeyState(VK_LBUTTON) & 0x8000) ? S_OK : DRAGDROP_S_DROP;
}
static HRESULT STDMETHODCALLTYPE dragFeedback(IDropSource *self, DWORD effect) {
    return DRAGDROP_S_USEDEFAULTCURSORS;
}
static IDropSourceVtbl dragMethods = {dragQI, dragAdd, dragRelease, dragContinue, dragFeedback};

// Windows Terminal received the press and still owns pointer capture.
// Wake only our own OLE queue with the actual pointer state. Do not send
// input to Terminal or to the receiving application. Retire this worker
// before the apartment thread can return to Go.
typedef struct {
    DWORD thread;
    HANDLE done;
} dragPump;
static DWORD WINAPI followPointer(void *arg) {
    // The position that Windows records for a queued message also depends
    // on the posting thread's DPI context, not only on its receiver.
    SetThreadDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    dragPump *pump = arg;
    while (WaitForSingleObject(pump->done, 16) == WAIT_TIMEOUT) {
        POINT pt;
        if (!GetPhysicalCursorPos(&pt)) {
            PostThreadMessageW(pump->thread, WM_KEYDOWN, VK_ESCAPE, 0);
            continue;
        }
        BOOL down = (GetAsyncKeyState(VK_LBUTTON) & 0x8000) != 0;
        PostThreadMessageW(pump->thread, down ? WM_MOUSEMOVE : WM_LBUTTONUP,
                           down ? MK_LBUTTON : 0, MAKELPARAM(pt.x, pt.y));
    }
    return 0;
}

static HRESULT dragOnThread(IDataObject *data, IDropSource *source) {
    MSG msg;
    PeekMessageW(&msg, NULL, 0, 0, PM_NOREMOVE);
    dragPump pump = {GetCurrentThreadId(), CreateEventW(NULL, TRUE, FALSE, NULL)};
    if (!pump.done) return E_OUTOFMEMORY;
    HANDLE worker = CreateThread(NULL, 0, followPointer, &pump, 0, NULL);
    HRESULT hr = E_OUTOFMEMORY;
    if (worker) {
        DWORD effect = DROPEFFECT_NONE;
        hr = DoDragDrop(data, source, DROPEFFECT_COPY, &effect);
        SetEvent(pump.done);
        WaitForSingleObject(worker, INFINITE);
        CloseHandle(worker);
        while (PeekMessageW(&msg, (HWND)-1, WM_MOUSEMOVE, WM_LBUTTONUP, PM_REMOVE)) {}
    }
    CloseHandle(pump.done);
    return hr;
}

static HRESULT offerFile(const WCHAR *path, HANDLE stop, HWND w) {
    // OLE and our source queue must agree on screen pixels, including
    // negative coordinates on a monitor with a different scale factor.
    DPI_AWARENESS_CONTEXT previous = SetThreadDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    HRESULT hr = OleInitialize(NULL);
    if (FAILED(hr)) {
        if (previous) SetThreadDpiAwarenessContext(previous);
        return hr;
    }
    IShellItem *item = NULL;
    IDataObject *data = NULL;
    hr = SHCreateItemFromParsingName(path, NULL, &IID_IShellItem, (void**)&item);
    if (SUCCEEDED(hr)) {
        hr = IShellItem_BindToHandler(item, NULL, &BHID_DataObject, &IID_IDataObject, (void**)&data);
        IShellItem_Release(item);
    }
    if (SUCCEEDED(hr)) {
        dragSource *source = CoTaskMemAlloc(sizeof(*source));
        if (!source) hr = E_OUTOFMEMORY;
        else {
            source->iface.lpVtbl = &dragMethods;
            source->refs = 1;
            source->stop = stop;
            hr = DRAGDROP_S_CANCEL;
            if (dragPosition(w) >= 2 && WaitForSingleObject(stop, 0) == WAIT_TIMEOUT)
                hr = dragOnThread(data, &source->iface);
            IDropSource_Release(&source->iface);
        }
        IDataObject_Release(data);
    }
    OleUninitialize();
    if (previous) SetThreadDpiAwarenessContext(previous);
    return hr;
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Boundary is the terminal that owned a pressed drag.
type Boundary struct{ hwnd C.HWND }

// Watch waits for a crossing, or for release outside after a crossing.
func (b *Boundary) Watch(ctx context.Context, release bool) bool {
	if b.hwnd == nil {
		b.hwnd = C.sourceWindow()
		if b.hwnd == nil {
			return false
		}
	}
	tick := time.NewTicker(12 * time.Millisecond)
	defer tick.Stop()
	for {
		state := C.dragPosition(b.hwnd)
		if state < 2 {
			return release && state == 1
		}
		if !release && state == 3 {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

// Offer starts a native copy with the button still held. The entire OLE
// lifetime, including initialization, stays on one worker thread.
func (b *Boundary) Offer(ctx context.Context, path string) error {
	if b.hwnd == nil {
		b.hwnd = C.sourceWindow()
	}
	if b.hwnd == nil {
		return nil
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	event := C.CreateEventW(nil, 1, 0, nil)
	if event == nil {
		return errors.New("could not prepare the Windows drag operation")
	}
	defer C.CloseHandle(event)
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		C.SetEvent(event)
		close(done)
	})
	hr := C.offerFile((*C.WCHAR)(unsafe.Pointer(p)), event, b.hwnd)
	if !stop() {
		<-done
	}
	if hr < 0 {
		return fmt.Errorf("could not start the Windows file drag (HRESULT 0x%08X)", uint32(hr))
	}
	return ctx.Err()
}
