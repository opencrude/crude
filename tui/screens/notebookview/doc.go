// Package notebookview is the interactive Jupyter notebook view of an editor
// tab for a .ipynb file. The editor owns the file bytes, saving and undo; the
// view parses the editor text with text/nbformat, shows the cells and their
// outputs, and turns each edit into new bytes that it gives back to the
// editor. Cells run in a Jupyter kernel that the workspace core owns, through
// core/shellport.NotebookKernels; every kernel call runs on a worker and its
// result comes back through Apply with the screen's ID and generation.
//
// The behaviour follows euporie and JupyterLab: command mode moves between
// cells and changes the notebook structure, edit mode edits one cell's source
// in a text area, and outputs show by MIME priority with pictures and
// interactive 3D scenes where the terminal can draw them.
package notebookview
