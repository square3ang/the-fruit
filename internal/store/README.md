# MongoDB compatibility

The web layer must authorize each title, including search hits, histories,
random results, included documents and file pages. `Store` does not grant ACLs.

* Read `documents` by `(namespace,title)`, `histories` by `(document,rev)`
  and registered `users` by `uuid`. Never return an IP as a display name.
  A missing head on an existing document blocks reads and edits. Keep the
  empty file placeholder intact. Hide troll/hidden revisions and suppressed logs.
* Resolve current image keys from `fileKey` against `KOBALL_FILE_BASE`.
  Use `https://images.example.org` or `/images`. Editing a file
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
  and `koball_audit` `{kind:1,target:1,number:1,_id:-1}` before high write volume.

For the integration suite, use an isolated local MongoDB and run
`KOBALL_TEST_MONGO_PORT=<port> go test -race ./internal/store` from `engine/`.
The suite creates and drops only random `store_test_*` databases on loopback.

## Document actions and limits

* A move requires admin status and edit and move permission on both titles.
  The destination must have no history, including deleted revisions. File moves
  are disabled. The server copies the latest text to revision 1 of the new
  title before appending a redirect at the old title. History, discussions,
  protections and stars stay at the old title. Check the destination namespace
  and protection policy before moving. On standalone MongoDB these two writes
  are not atomic. A conflict, timeout or crash can leave a copy without a
  redirect. Inspect both histories before retrying. Preserve intervening edits;
  manually add the redirect only after verifying the destination text.
* Delete appends a tombstone. Previous revisions and existing object URLs can
  still be read. Deletion is not a privacy or object-removal mechanism. Restore
  a file via an explicit revision revert, which also restores the old key.
* Hiding or restoring a previous text revision requires `admin`, `hide_revision`
  and edit access. The latest `koball_audit` decision for each title and revision
  controls direct reads and merged lists. Keep this collection when restoring
  backups. Older builds that ignore it will expose hidden revisions. Native
  hidden and troll revisions remain unavailable. Hiding does not erase copies
  in other revisions, pages or object storage.
* Batch revert requires both `admin` and `batch_revert`. Confirm up to ten
  distinct non-file titles with two visible, live revisions. Each reverts one
  edit and records the actor and reason. A changed head invalidates the preview.
  Individual writes may still conflict after confirmation; check each history.
* Special lists and backlinks scan current text. They recognize direct links,
  includes and redirects in source, not all rendered links or literal contexts.
  Review cost before scaling. Diff shows one changed range. Line attribution
  estimates unchanged prefixes and suffixes across up to 30 visible revisions;
  gaps stop attribution. Contributions match display names in the latest 500
  changes. Edit requests are public discussions subject to discussion ACLs.
