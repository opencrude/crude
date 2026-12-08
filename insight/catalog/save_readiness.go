package catalog

// SaveReadiness declares an observed startup condition for servers whose save
// handler requires a loaded project. It qualifies admission, not build results.
type SaveReadiness struct {
	Capability       string `json:"capability"`
	Method           string `json:"method"`
	ReadyField       string `json:"ready_field"`
	ProjectScanToken string `json:"project_scan_token"`
}
