# Security model of miner

The miner is the tool an autonomous agent changes a codebase through, so every command that changes
something is built to fail safely rather than to fail rarely. The trust boundary is the project: the
agent may change the project's files through the miner, it may not reach outside the project, rewrite
the miner's own data or change what is protected.

- **Confinement**: every path goes through `store.Clean` (no `..`, no absolute path, no drive letter, no
  NUL). On disk, `store/local` opens the project through an `os.Root`, so no path, symbolic links
  included, reaches outside it, and links are never listed or walked. An absolute path on the command
  line is accepted only when it lies inside the project folder.
- **Atomic writes**: every file the miner writes (source files, the index, the catalog) appears whole or
  not at all: on disk through a synced temporary file renamed into place, on S3 as one PUT or a completed
  multipart upload.
- **Locking**: every change takes the cross-process lock of the data folder (`<data dir>/lock`, an
  atomic exclusive create; `If-None-Match: *` on S3), so two miner processes, on one machine or on
  several sharing a bucket, never race on the same index or source file. The holder renews the lock
  while it holds it; the lock of a crashed process expires (30 s) and is taken over.
- **Blacklist**: `<data dir>/blacklist` holds one regular expression per line, matched against each
  path; every command that would change a matching path refuses it and says which pattern protects it
  (`get blacklist PATH`, `list blacklist`). The default protects `Makefile`, `*.sh` and the data folder
  itself. Read commands are not affected.
- **Data folder**: the index, the history, the lock, the blacklist and the descriptors live in one folder
  of the project (`.miner/` by default, `--data-dir`, `$MINER_DATA_DIR` or `miner.Options.DataDir`).
  That folder is always on the blacklist and skipped by the index walk, so an agent cannot rewrite the
  miner's own bookkeeping.
- **Seals**: a folder or file can be sealed (`update folder PATH --seal`, `update file PATH --seal`;
  `UpdateFolder` / `UpdateFile` with `Seal: "sealed"`). Every command that would change sealed content
  (create, update, delete, move, copy, revert) refuses it with a message naming the seal; `replace` and
  `delete comment` leave it alone and report it. An open parent folder cannot delete or move a sealed
  child. Only an explicit `--open` lifts a seal; `--inherit` drops a folder's own value and refuses a
  sealed one. Every seal change is journaled.
- **History**: every change is one event of the hash-chained journal of the knowledge workspace (the
  catalog `<data dir>/knowledge/catalog.bolt`; the content before and after is stored once per hash
  under `<data dir>/knowledge/blobs/`). Editing or deleting a past event breaks the chain
  (`knowledge.Workspace.Verify`). Every change can be taken back (`revert change`, `revert marker`).
- **Credentials**: a project on S3 takes its credentials only from the standard AWS chain
  (`AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, `AWS_PROFILE` and the shared files, SSO, an instance
  role), never from a flag or the `--store` URL: a URL with user information is refused and not
  repeated in the error.
- **What is indexed**: the index walk honours the repository's `.gitignore` (unless `--no-gitignore`),
  so a `.env` or a credentials file that is declared not to be source is not read into the index or the
  catalog.

The blacklist is the part worth configuring deliberately: it is a deny-list of paths no command may
change, and an agent that hits one is told so plainly rather than being allowed to route around it.
