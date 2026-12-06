# fsnotify Windows shutdown fix

Pinned from [fsnotify v1.10.1](https://github.com/fsnotify/fsnotify/tree/v1.10.1),
commit `76b01a6e8f502187fecedea8b025e79e5a86085c`. Go's module sum for
the upstream release is `h1:b0/UzAf9yR5rhf3RPm9gf3ehBPpf0oZKIjtpKrx59Ho=`.
This copy retains the license, module files and production Go sources.
It omits upstream test fixtures and CI.

The only production change is the Windows `sendError` fix from
[upstream pull request #801](https://github.com/fsnotify/fsnotify/pull/801).
When an error cannot be delivered during shutdown, return the close request
to the reader. Without the fix, the reader can wait for more I/O while
`Close` waits for a reply that cannot arrive. This interrupted the Windows
suite in `TestDocumentWatchRemovedDirectoryReleasesAndReopens`.

Run `go test ./...` from this directory on Windows to check the focused
regression. From the repository root, run `go test ./workspace/livedoc
./core/internal/filewatch` with the native build environment. Remove the
replacement when an upstream release includes the fix and both checks pass.
