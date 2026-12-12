// Package nbformat reads and writes Jupyter notebooks (nbformat 4.x)
// losslessly, for the notebook editor view that keeps the .ipynb bytes in the
// ordinary editor buffer and turns cell operations into new bytes.
//
// Parse keeps every saved value, unknown keys included, with its original
// JSON text (numbers are never reformatted) and key order, and it detects the
// file's formatting style: indentation, sorted or insertion key order,
// escaping of non-ASCII characters, the final newline, and multiline text as
// lists of lines or single strings. Marshal of an unchanged notebook returns
// the parsed bytes; after an edit it writes unchanged values as saved and
// changed values in the detected style, which for files written by Jupyter
// is exactly what Python nbformat would write.
//
// The package also converts kernel IOPub messages into outputs and applies
// them like a Jupyter frontend (stream merging, clear_output(wait=True),
// update_display_data), and it has terminal text helpers for carriage
// returns, backspaces and ANSI escapes.
package nbformat
