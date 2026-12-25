// Package sessionimport reads the sessions that other coding agents keep on
// this computer, without starting those agents and without writing to their
// files.
//
// A source is data (sources.json): the agent's name, the AgentsView reader of
// each of its stores and where each store is on each platform. The readers
// (go.kenn.io/agentsview/parser, in third_party/agentsview) read the agent's
// own files; this package turns what they read into a Session: the messages
// in order, their timestamps, the model and provider that wrote them, tool
// calls with their complete results, attachments with their bytes, usage and
// the source records of each message, unchanged. A part that the source does
// not hold, or holds only in part, is reported in Session.Incomplete instead
// of being guessed.
//
// Reading never changes the source. Files are opened read-only. A SQLite
// store is copied, with its write-ahead log, to a private folder and read
// there, because SQLite can write to a database (and create its -wal and -shm
// files) even when a reader only queries it.
package sessionimport
