// Package pdfdoc reads PDF files with PDFium, built for WebAssembly and run
// by wazero, so it needs no C library. It opens a document from a Source that
// reads it a part at a time, measures its pages, draws any part of a page at
// any scale, and reads each page's text with the box of every character, its
// links and the document's outline. It has no UI state.
//
// A small set of PDFium instances serves every open document. Each call
// takes a free instance, opens the document there when it is not open yet,
// and gives the instance back when it returns. Calls block, so callers run
// them on their own goroutines, never on the UI goroutine.
package pdfdoc
