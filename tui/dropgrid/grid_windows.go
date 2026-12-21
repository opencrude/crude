//go:build windows && cgo

package dropgrid

/*
#cgo LDFLAGS: -lole32 -loleaut32 -luser32
#define COBJMACROS
#define INITGUID
#include <windows.h>
#include <uiautomation.h>

// Windows Terminal forwards paths as clipboard input without coordinates.
// Query its public text provider, not the HWND's client dimensions (which
// include tabs, split panes, gutters and window padding). Never read text.
static int pointInTerminal(int cols, int rows, int *x, int *y) {
    POINT pt;
    HWND foreground = GetForegroundWindow();
    WCHAR name[64];
    if (!foreground || !GetClassNameW(foreground, name, 64) ||
        wcscmp(name, L"CASCADIA_HOSTING_WINDOW_CLASS") ||
        !GetPhysicalCursorPos(&pt)) return 0;
    if (FAILED(CoInitializeEx(NULL, COINIT_MULTITHREADED))) return 0;
    IUIAutomation *client = NULL;
    IUIAutomationElement *element = NULL, *focused = NULL;
    IUIAutomationTextPattern *text = NULL;
    IUIAutomationTextRangeArray *visible = NULL;
    IUIAutomationTextRange *cell = NULL;
    SAFEARRAY *rects = NULL;
    BSTR className = NULL;
    int ok = 0, count = 0, moved = 0;
    BOOL same = FALSE;
    double *r;
    if (FAILED(CoCreateInstance(&CLSID_CUIAutomation, NULL, CLSCTX_INPROC_SERVER,
                                &IID_IUIAutomation, (void **)&client)) ||
        FAILED(IUIAutomation_ElementFromPoint(client, pt, &element)) || !element ||
        FAILED(IUIAutomationElement_get_CurrentClassName(element, &className)) ||
        !className || wcscmp(className, L"TermControl") ||
        FAILED(IUIAutomation_GetFocusedElement(client, &focused)) || !focused ||
        FAILED(IUIAutomation_CompareElements(client, element, focused, &same)) || !same ||
        FAILED(IUIAutomationElement_GetCurrentPatternAs(element, UIA_TextPatternId,
                           &IID_IUIAutomationTextPattern, (void **)&text)) || !text ||
        FAILED(IUIAutomationTextPattern_GetVisibleRanges(text, &visible)) || !visible ||
        FAILED(IUIAutomationTextRangeArray_get_Length(visible, &count)) || count != 1 ||
        FAILED(IUIAutomationTextRangeArray_GetElement(visible, 0, &cell)) || !cell ||
        FAILED(IUIAutomationTextRange_MoveEndpointByRange(cell, TextPatternRangeEndpoint_End,
                              cell, TextPatternRangeEndpoint_Start)) ||
        FAILED(IUIAutomationTextRange_MoveEndpointByUnit(cell, TextPatternRangeEndpoint_End,
                              TextUnit_Character, 1, &moved)) || moved != 1 ||
        FAILED(IUIAutomationTextRange_GetBoundingRectangles(cell, &rects)) || !rects ||
        SafeArrayGetDim(rects) != 1 || rects->rgsabound[0].cElements != 4 ||
        SafeArrayGetElemsize(rects) != sizeof(double) ||
        FAILED(SafeArrayAccessData(rects, (void **)&r))) goto done;
    if (r[2] > 0 && r[3] > 0 && pt.x >= r[0] && pt.y >= r[1] &&
        pt.x < r[0] + cols*r[2] && pt.y < r[1] + rows*r[3] &&
        GetForegroundWindow() == foreground) {
        *x = (int)((pt.x-r[0])/r[2]);
        *y = (int)((pt.y-r[1])/r[3]);
        ok = 1;
    }
    SafeArrayUnaccessData(rects);
done:
    if (rects) SafeArrayDestroy(rects);
    if (cell) IUIAutomationTextRange_Release(cell);
    if (visible) IUIAutomationTextRangeArray_Release(visible);
    if (text) IUIAutomationTextPattern_Release(text);
    if (focused) IUIAutomationElement_Release(focused);
    if (element) IUIAutomationElement_Release(element);
    if (client) IUIAutomation_Release(client);
    SysFreeString(className);
    CoUninitialize();
    return ok;
}
*/
import "C"

// Point measures the focused text grid off the UI goroutine. Its result is
// only a destination suggestion; it cannot tell a paste from a drop.
func Point(cols, rows int) (int, int, bool) {
	var x, y C.int
	ok := C.pointInTerminal(C.int(cols), C.int(rows), &x, &y)
	return int(x), int(y), ok != 0
}
