# fsnotify fixes for Windows shutdown and Linux moves

Pinned from [fsnotify v1.10.1](https://github.com/fsnotify/fsnotify/tree/v1.10.1),
commit `76b01a6e8f502187fecedea8b025e79e5a86085c`. Go's module sum for
the upstream release is `h1:b0/UzAf9yR5rhf3RPm9gf3ehBPpf0oZKIjtpKrx59Ho=`.
This copy retains the license, module files and production Go sources.
It omits upstream test fixtures and CI.

There are two production changes. The first is the Windows `sendError` fix from
[upstream pull request #801](https://github.com/fsnotify/fsnotify/pull/801).
When an error cannot be delivered during shutdown, return the close request
to the reader. Without the fix, the reader can wait for more I/O while
`Close` waits for a reply that cannot arrive. This interrupted the Windows
suite in `TestDocumentWatchRemovedDirectoryReleasesAndReopens`.

The second is in `backend_inotify.go`. When a watched folder moved and was then
deleted, `handleEvent` sent an error while it held the mutex. A program that
adds folders on the goroutine that reads the errors then waited for ever.
`handleEvent` now returns its error, and the reader sends it without the mutex.
An `EINVAL` for such a folder is not an error: the kernel removed the watch.
`TestAddDoesNotWaitForAnErrorOfAMovedFolder` in `core/internal/filewatch`
checks both.

Run `go test ./...` from this directory on Windows to check the focused
regression. From the repository root, run `go test ./workspace/livedoc
./core/internal/filewatch` with the native build environment. Remove the
replacement when an upstream release includes the fix and both checks pass.
