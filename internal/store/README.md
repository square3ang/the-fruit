# MongoDB compatibility

The web layer must authorize each title, including search hits, histories,
random results, included documents and file pages. `Store` does not grant ACLs.

* Read `documents` by `(namespace,title)`, `histories` by `(document,rev)`
  and registered `users` by `uuid`. Never return an IP as a display name.
  A missing head on an existing document blocks reads and edits. Keep the
  empty file placeholder intact. Hide troll/hidden revisions and suppressed logs.
* Resolve current image keys from `fileKey` against `KOBALL_FILE_BASE`.
  Use `https://koballimg.square3a.ng` or `/koballwikiimg`. Editing a file
  description preserves its key. The store never uploads or deletes R2 objects.
* Freeze legacy writers before enabling edits. Each new edit appends one
  `koball_revisions` document. The unique `_id` is `<decimal rev>:<title>`.
  A stale base or duplicate key returns `ErrConflict`. Existing document UUIDs
  persist. New pages use a new identifier. No startup writes or index builds.
* Before rollback, stop writes and back up the complete database, including
  all `koball_*` collections. The old service cannot display new changes.
  Keep it read-only until changes are reconciled. Never run concurrent writers
  against two versions of the wiki.
* Search and random selection scan current texts for the small migrated wiki.
  Monitor memory and query latency as it grows. Consider indexes on
  `koball_revisions` `{title:1,rev:-1}` and `{time:-1,title:1,rev:-1}`
  before high write volume.

For the integration suite, use an isolated local MongoDB and run
`KOBALL_TEST_MONGO_PORT=<port> go test -race ./internal/store` from `engine/`.
The suite creates and drops only random `store_test_*` databases on loopback.
