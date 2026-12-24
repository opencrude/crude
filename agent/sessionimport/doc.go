// Package sessionimport reads the sessions that other coding agents keep on
// this computer, without starting those agents and without writing to their
// files.
//
// A source is data (sources.json): the agent's name, where it keeps its
// sessions on each platform and the format of its files. A format reader turns
// the agent's own files into a Session: the messages in order, their
// timestamps, the model and provider that wrote them, tool calls with their
// complete results, attachments with their bytes, plans, usage and the raw
// records that Crude does not map. A part that the source does not hold, or
// holds only in part, is reported in Session.Incomplete instead of being
// guessed.
//
// Reading never changes the source. Files are opened read-only. A SQLite
// store is copied, with its write-ahead log, to a private folder and read
// there, because SQLite can write to a database (and create its -wal and -shm
// files) even when a reader only queries it.
package sessionimport
