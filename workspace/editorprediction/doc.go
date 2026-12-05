// Package editorprediction answers Errand suggestion requests for open
// documents. It reads text and recent edits from livedoc, checks the token
// budget, asks the configured model and checks each answer before a shell
// shows it. The workspace configures it from the saved preferences.
package editorprediction
