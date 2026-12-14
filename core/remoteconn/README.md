# Client remote connections

`remoteconn` is client-machine state, never selected-core state. `DefaultPath()`
resolves `$CRUDE_HOME/<buildinfo.DataDir>/remotes/connections.json`, adjacent to
`client-state.db`. The dedicated directory is private (0700 on POSIX), documents
and lock files are 0600. Existing broad modes or symlinks fail closed, not chmod
or reset. No format migration, legacy reader, or corrupt-file fallback exists.

## Host integration

1. Open metadata with `Open(path)` and secrets with
   `OpenSecrets(filepath.Dir(path), SecretOptions{...})`, off the UI goroutine.
2. Generate a stable, client-local connection ID. Save only `Connection` metadata.
   A web connection is its `http` or `https` address plus the paired core's
   32-character link fingerprint; `ParseWebAddress` reads the `#pair=` pin from
   the address the core shows. A web connection without a fingerprint
   (`NeedsPairing`) must pair before it is used. SSH aliases retain system SSH
   configuration; a zero SSH port means inherit. SSH passwords are not part of
   this API.
3. Save the device's link identity seed (`remotelink.Identity.Seed`) separately
   with `Secrets.Set`, only after pairing succeeded. OS keychain
   entries are scoped by the absolute client-profile directory. File fallback
   requires both explicit `AllowFileFallback` and a `Notice` callback that shows
   a persistent notice. Get also shows that notice. A temporarily inaccessible
   existing keychain entry never silently becomes a file credential.
4. Call `RecordUse` only after successful backend/workspace attachment. It retains
   twenty recent workspaces per backend (including `local`); backend paths are
   opaque strings, not client filesystem paths.
5. On Remove, delete the credential first. If deletion fails, keep the connection
   visible so the user can retry. Metadata removal alone cannot revoke a core
   device: invoke the core host's Revoke action independently.

All reads return detached values. File mutations use an OS file lock, reread the
latest complete document, and atomically replace it with file+directory syncing
through `fileio`. `fileio.WriteCommitted(err)` means replacement committed before
a durability warning; do not replay a stale mutation blindly. Native keychain
writes and local JSON publication are not a cross-system transaction: a storage
failure after keychain success can leave an orphan keychain item. Preserve the
connection ID for repair; do not infer failed Set guarantees no external effect.
The callbacks must not synchronously reenter the same store. Keychain APIs may
block at the OS boundary; request cancellation fences file operations but cannot
cancel a platform keychain call already executing.

POSIX mode checks are enforced; Windows permissions inherit the user's profile
directory ACL (Go mode bits are not Windows ACLs). Native macOS/Windows keychain
and ACL behavior requires platform acceptance beyond package tests.

## Core authentication integration

The core side lives in `core/remoteaccess` and `core/remotelink`; this package
holds no core state. See [the browser shell reference](../../docs/reference/browser-shell.md)
for the endpoint, the pairing protocol and the cryptography.

A client pairs with `coreclient.DialLink` and `remotelink.ClientConfig{Pair: true}`
pinned to the fingerprint from the address. Both screens show the same seven
emoji; the person confirms on the device and the host's owner accepts on the
core. Only then does the client save the identity seed and the fingerprint. A
changed address or a changed core never reuses a saved identity. Removing a
connection here deletes its secret first; it does not revoke the device on the
core. The host's owner removes the device in Remote access settings.
