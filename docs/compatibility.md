# gorm-opengauss compatibility matrix

This matrix records what was actually executed on openGauss 7.0.0. It complements
[changelog.md](changelog.md) and the release scope in the README.

## Legend

| Mark | Meaning |
| --- | --- |
| ✅ | Verified live on the listed server build and compatibility mode |
| ❌ | The server rejects the feature; the documented dialect boundary covers it |
| — | Not applicable in that mode |

## Validation environment

| Item | Value |
| --- | --- |
| Server | openGauss **7.0.0 build 2397a86f** |
| Date | 2026-12-17 |
| Driver | `github.com/cocosip/go-opengauss` **v0.3.0** |
| GORM | `gorm.io/gorm` **v1.31.2** |
| Account | `ogadmin` (`SYSADMIN`) |
| TLS | `sslmode=require` |
| Databases | `appdb` (PG), `appdb_a` (A), `appdb_b` (B), `appdb_c` (C), `appdb_d` (D) |

The 33-test live suite passed with `enable_thread_pool=on`: 31 pass / 2 skip in PG, A, C and D, 32 pass /
1 skip in B. The two skips are the B-only boundary case on non-B modes and the listener case under
thread-pool mode; the listener passed separately in all five databases with the thread pool temporarily
off. Logical replication passed as `ogadmin` in all five. The previous v0.2.0 run (2026-12-15) also passed
and is superseded by this v0.3.0 run. openGauss 6.x/5.x are not verified and are out of scope for this
release.

This matrix is the recorded 2026-12-17 run on driver v0.3.0, GORM v1.31.2 and Go 1.26.0. The current v0.5.0
module pins driver v0.5.0 and Go 1.27.0. Driver v0.4.0 raises its minimum Go toolchain only, and v0.5.0 adds
`Config.Passfile`/`Config.SSLPassword` and fixes MD5-SHA256 authentication; neither changes the driver API or
dialect behaviour used here, so the live matrix was not re-run for v0.4.0 or v0.5.0. The offline suite and
integration-test compilation pass on the v0.5.0 baseline.

## Feature matrix

| Feature | 7.0 PG | 7.0 A | 7.0 B | 7.0 C | 7.0 D |
| --- | --- | --- | --- | --- | --- |
| Connect, version probe, compatibility-mode detection | ✅ | ✅ | ✅ | ✅ | ✅ |
| Compatibility-mode declaration (`compatibilityMode` DSN / `Config.CompatibilityMode`) | ✅ | ✅ | ✅ | ✅ | ✅ |
| Identifier quoting: double quotes, backticks in B | ✅ | ✅ | ✅ | ✅ | ✅ |
| `$n` placeholders, `Explain` | ✅ | ✅ | ✅ | ✅ | ✅ |
| Type mapping: `serial`, `numeric(20,0)`, `varchar`/`text`, `timestamptz`, `bytea` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `[]byte` on `bytea`; `Bytea` value | ✅ | ✅ | ✅ | ✅ | ✅ |
| Typed arrays (`bigint[]` / `text[]`) | ✅ | ✅ | ✅ | ✅ | ✅ |
| `hstore` via `gorm:"type:hstore"` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `NullTime` round trip | ✅ | ✅ | ✅ | ✅ | ✅ |
| Vector text round trip and distance operators | ✅ | ✅ | ✅ | ✅ | ✅ |
| `Create` + `RETURNING` generated key | ✅ | ✅ | ✅ | ✅ | ✅ |
| Standard `ON CONFLICT` | ✅ | ✅ | ❌ server `0A000` | ❌ server `0A000` | ❌ server `0A000` |
| `ON DUPLICATE KEY UPDATE` dialect fallback | — | — | ✅ | ✅ | ✅ |
| Generated key read back from an upsert | ✅ | ✅ | ❌ server rejects `RETURNING` | ✅ | ✅ |
| `OnConflict{DoNothing:true}` | ✅ | ✅ | ✅ | ✅ | ✅ |
| Transactions and savepoints | ✅ | ✅ | ✅ | ✅ | ✅ |
| `LIMIT` / `OFFSET` pagination | ✅ | ✅ | ✅ | ✅ | ✅ |
| `FOR UPDATE`, `FOR SHARE`, `FOR KEY SHARE`, `SKIP LOCKED` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `AutoMigrate` create, incremental, comment, idempotent second run | ✅ | ✅ | ✅ | ✅ | ✅ |
| Changed column comment sync (including quote and backslash) | ✅ | ✅ | ✅ | ✅ | ✅ |
| Index introspection, rename and drop | ✅ | ✅ | ✅ | ✅ | ✅ |
| Column rename and drop | ✅ | ✅ | ✅ | ✅ | ✅ |
| Error translation `23505` (`ErrDuplicatedKey`) | ✅ | ✅ | ✅ | ✅ | ✅ |
| Error translation `23503` / `23514` | ✅ | ✅ | ✅ | ✅ | ✅ |
| Prepared binary results with GORM `PrepareStmt` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `WithConn` + `DetectCapabilities` / `DetectVectorTypes` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `CopyIn` through `db.Transaction`; `COPY … TO STDOUT` via `WithConn` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `ExecuteMultiSearch` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `NewListener` / `Listen` / `Unlisten` (thread pool off) | ✅ | ✅ | ✅ | ✅ | ✅ |
| Logical replication helpers through `db.DB()` | ✅ | ✅ | ✅ | ✅ | ✅ |
| Empty string semantics (A: NULL; others: empty string) | ✅ | ✅ | ✅ | ✅ | ✅ |
| Bare `numeric` precision (B: rounds to `decimal(10,0)`; others keep fractional) | ✅ | ✅ | ✅ | ✅ | ✅ |

### Notes on the boundary rows

- **B/C/D upsert.** `INSERT … ON CONFLICT` is rejected with SQLSTATE `0A000` in B (`B_FORMAT`), C
  (`C_FORMAT`) and D (`D_FORMAT`); the dialector uses `ON DUPLICATE KEY UPDATE`. PG and A use the
  standard form.
- **B upsert key readback.** B rejects `RETURNING` on any upsert, so the key stays unset after an
  upsert; the dialect drops `RETURNING`. C and D accept it and keep the clause; PG and A use the
  standard `ON CONFLICT … RETURNING`.
- **C/D key updates.** C and D reject assigning a primary or unique key column in the update list.
  `UpdateAll` drops those columns; an explicit assignment to one fails closed.
- **Listener.** `LISTEN` is rejected while `enable_thread_pool=on` (SQLSTATE `0A000`). The five
  `NewListener` cases were verified with the thread pool temporarily set to `off`; the setting was
  restored to `on` afterwards. The integration suite skips this case when the server is in thread-pool
  mode.
- **Error translation.** `23505` (unique), `23503` (foreign key) and `23514` (check) all have live cases.
- **Compatibility-mode declaration.** The live case opens connections with `compatibilityMode` and
  `compatibility_mode`, verifies a concrete `Config.CompatibilityMode` is passed to the driver connector
  (including a mixed-case `CopyIn` through the declared mode), and rejects a conflicting declaration.
- **Column comments.** The live case changes an existing column comment to a value containing a single
  quote and a backslash, confirms the catalog reflects it, and confirms an unchanged third
  `AutoMigrate` emits no `COMMENT` statement.

## Evidence

- Integration suite: `go test -tags=integration ./tests/integration -run OpenGauss -count=1`.
- Acceptance runner: `go run ./cmd/gorm-ogtest -target name=dsn ... -out gorm-ogtest-report.json`.
- Per-target counts are summarized above; verification commands are in the README and release history is in
  [changelog.md](changelog.md).
