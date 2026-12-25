package coreprotocol

// ClientFilesPDF asks the core's PDF engine for a part of a PDF file. A shell
// that runs in a browser has no engine of its own, and a page's picture is
// smaller than the file that it is from.
const ClientFilesPDF = "client_files.pdf"

// PDFRequest asks one question about a PDF file. The question and its answer
// belong to the PDF engine (tui/pdfdoc); the core only checks the path.
type PDFRequest struct {
	Path     string `json:"path"`
	External bool   `json:"external,omitempty"`
	Question []byte `json:"question"`
}

// PDFReply is the engine's answer, with the picture of a page if it asked for
// one.
type PDFReply struct {
	Answer  []byte `json:"answer"`
	Picture []byte `json:"picture,omitempty"`
}
