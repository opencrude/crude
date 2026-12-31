# Files on Disk and Every View of Them

> Status: CURRENT.

Read this before you change the file tree, file searches, open files, the file
watcher, Local History capture or any code that writes files.

The disk owns which files exist. Everything else is a copy, and each copy has
one owner that compares it with the disk. A notification of the operating system
never carries the truth. It only makes a look come sooner. Network drives,
containers, full queues and renamed folders lose notifications, so nothing may
depend on one.

## Owners

| Copy | Owner | How it stays right |
|---|---|---|
| Folders that shells show | `core/internal/filewatch.Listings`, one for each workspace | Reads the shown folders after each change by Crude, after each notification and on a short clock. It publishes what the shells do not know |
| Rows of one tree | `tui/filetree.Model`, filled only by `viewmodel.treeReads` | Reads a folder again when the core names it. A failed read is tried again |
| Names for the tree search, Attach Files and folder pickers | `refreshTreeSearch` in `tui/viewmodel/tree_path_search.go` | A new or removed name drops the kept list. An open search reads the names again and keeps the person's place |
| Go to File, Find in Files | None. Each request reads the disk | |
| Text of open files | `workspace/livedoc` | Project events on Windows, directory watches elsewhere, and a cheap look at size and time every two seconds or more |
| Text index, language servers | The project watcher in `core/internal/filewatch` | Ordered reports. A lost report is a gap: the index and the servers read the project again |
| Local History | `workspace/historyruntime` | Gets the same reports as the shells. It has no watcher of its own. A periodic capture closes gaps |
| Git status | `state.git` in the core; `tui/viewmodel/git_snapshot.go` for each shell | Every report arms one read. The clock of `Listings` also compares the size and time of the files that `git` changes (`gitState`). A slow read covers the rest |

A shell never watches the disk. The layout gate
([LAYOUT-WATCH](code-layout.md#layout-watch)) refuses another watcher.

## A change by Crude

Every writer takes the lease in `workspace/fileio/mutation_lease.go`. Its release
calls `fileio.OnMutation`, which wakes `Listings`. A new writer needs no report of
its own. It must take the lease.

The tree makes, renames, moves and copies files off Update. It
then reads the folders again, also after a refusal: "already exists" names an
entry that the tree must show. A new entry is selected and its folders open.

The core also reads the Git status after each request that writes files
(`writesFiles` in `core/services.go`). The change can be in a folder that nobody
shows, and then nothing else tells Git to look when the system loses its report.

## Names

A name is bytes that the system chose. Never assume that it is valid text, that
it has no line break, or that two names that look the same are the same.

- A success means that the folder has exactly the name that was asked for.
  Windows drops dots and spaces at the end, takes text after a colon as a stream
  of another file, opens devices for names such as `NUL`, and replaces broken
  text. `fileio.CheckName` refuses these names. Every writer that makes a file
  calls it.
- `cell.SafeCluster` puts a mark in place of broken text and control characters.
  Raw bytes of a name never reach the terminal.
- A new file takes a free name in one step (`O_EXCL`). A check before the write
  can be old, and a link whose target is gone also takes its name.
- A move and the publication of a staged copy use `fileio.RenameNoReplace`.
  The platform refuses an entry created by another writer, even after the
  preview. If the kernel or file system does not support exclusive rename,
  these two operations retain their earlier check followed by rename. That
  fallback cannot exclude a simultaneous writer outside Crude.
- Rename and delete act on a link, never on what it names. The folder of the
  entry can hold no link.
- A rename that changes only the case of a name works on disks that ignore case.
- Windows can refuse to rename a folder while a program holds a handle to
  another folder inside it. The core watches the project from the root, even
  before a project scan. Opening a document or listing a folder does not hold
  its subfolders open. The same native watch stays in use during the scan.
- `livedoc` receives Windows events before the tree filters them. It drops
  restored project watches when the root watch starts. Files outside the
  project keep their own directory watches. Either source wakes the same
  bounded inbox. If another program moves a folder, the old path is missing:
  keep the text and savepoint for recovery. Never guess the destination.
- Only files in an open document's folder and changes to its ancestors need
  the document inbox. A folder timestamp change is not a write to each file:
  reading them can prevent another program from replacing a file on Windows.

## Lost notifications

`Listings` remembers what the shells know of each shown folder. When a look finds
a new or removed name that the system does not report within three seconds, the
project watcher runs its overflow recovery: it watches folders without a watch,
and the text index and language servers start from the disk. Recoveries wait
longer each time, from 30 seconds to 10 minutes.

`CRUDE_FILE_EVENTS=off` makes Crude ignore all notifications. Use it to find out
whether a problem comes from a lost one. Everything must still work, a little
later.

## Limits

Work and memory do not grow with the number of changes.

| Place | Limit |
|---|---|
| Looks at shown folders | One each second, and at most 1% of the time. After Crude's own change at most 10%. The faster of the last two looks counts, so that one slow moment of the computer does not stop the looks |
| One look | 256 changes, then one request to read the open folders |
| One publication to shells | 256 files, each named once, then one request to read the open folders |
| Reads of one shell | 8 at once; one for each folder at a time, and one more after it whatever happened meanwhile. A busy folder rests ten times its last read, at most two seconds |
| Retries of one folder | 6, later each time. The next change starts them again |
| Rescans under an open tree search | One at a time, with a rest of ten times the last scan |
| Reports of open files | 1024 files, then one read of the open files |
| Repairs of the project watcher after lost events | One each second, and at most a tenth of the time. The first one starts at once |
| Text index | A file that waits is read once whatever happened to it. Reads and builds take a fifth of one processor at most |
| Comparison of project files for the language servers | One, with a rest of four times the last one, at most five seconds |
| Local History captures | One, with a rest of ten times the last one |
| Buffer of a watched folder on Windows | 16 KiB for external documents. The project has one 64 KiB subtree watch and a 64 KiB parent watch for the root name |

## Proof

`tui/viewmodel/tree_disk_sync_test.go` makes files, folders, renames, bursts and
folders that come back, through the tree, through the core and from outside, and
compares every open folder with the disk. It runs with and without
notifications. `CRUDE_SYNC_SEED` repeats a run. `CRUDE_SYNC_ROOT` puts the
projects on another disk, for example `/mnt/c` in WSL. A storm test counts the reads.
`tui/viewmodel/git_disk_sync_test.go` edits, commits, renames and switches
branches with `git`, and compares the header, the Git panel and the marks in the
tree with what `git` says.
`tui/viewmodel/tree_names_test.go` fills folders with strange and broken names,
fixed ones and random mixes, and compares the tree, its search and Git with the
disk. It then makes, renames, copies and deletes such names through the core and
checks that each answer is true.
`core/internal/filewatch/listings_test.go` covers the owner itself.
`core/internal/filewatch/documents_windows_test.go` uses another process to
rename a folder above an open file and checks the retained unsaved edit.
