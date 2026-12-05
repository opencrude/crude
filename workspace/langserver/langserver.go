// Package langserver owns the lifetimes of language servers and of the
// documents they see.
//
// A Manager starts, synchronizes, restarts and retires server processes, and
// qualifies every answer with the exact source, producer and context it
// describes. Expensive root discovery, startup and shutdown run on its
// serialized worker; enabling intelligence never opens sources by itself.
//
// The manager does not know the workspace. It reads canonical documents
// through Sources and receives its transport from a lspclient.Runtime, so the document
// service, the editor views and the agent probes sit above it and call in.
package langserver
