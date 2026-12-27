package editor

// SignalDiskChanged asks for a new read of the file of an editor without a
// core document. The core follows the files of the others.
func (e *Editor) SignalDiskChanged() {
	e.diskChanged = e.open && e.documentProjection == nil
}

// DiskChanged reports and takes the request for a new read.
func (e *Editor) DiskChanged() bool {
	changed := e.diskChanged
	e.diskChanged = false
	return changed && e.open
}
