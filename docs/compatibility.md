# gorm-opengauss compatibility matrix

This matrix records what has actually been executed. It complements
[development.md](development.md), which remains the source of truth for task status.

## Legend

| Mark | Meaning |
| --- | --- |
| ✅ | Verified live on the listed server build and compatibility mode |
| ❌ | The server rejects the feature; the documented dialect boundary covers it |
| ◐ | Implemented and covered offline/unit tests only, not verified live |
| ⬜ | Not verified: no suitable server was available |
| — | Not applicable in that mode |

## Validation environment

| Item | Value |
| --- | --- |
| Server | openGauss **7.0.0 build 2397a86f** |
| Date | 2026-12-15 |
| Driver | `github.com/cocosip/go-opengauss` **v0.2.0** |
| GORM | `gorm.io/gorm` **v1.31.2** |
| Account | `ogadmin` (`SYSADMIN`) |
| TLS | `sslmode=require` |
| Databases | `appdb` (PG), `appdb_a` (A), `appdb_b` (B), `appdb_c` (C), `appdb_d` (D) |

The C and D databases were created on the same 7.0.0 instance for this validation. No openGauss
6.x or 5.x server was available, so those two version columns remain unverified and are tracked by
G30/G33 in [development.md](development.md).

## Feature matrix

The `7.0.0` columns are the five compatibility modes on the server above. A `✅` cell means the
behavior was run live in that mode; it does not claim the same result on 6.x or 5.x.

| Feature | 7.0 PG | 7.0 A | 7.0 B | 7.0 C | 7.0 D | 6.x | 5.x |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Connect, version probe, compatibility-mode detection | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Identifier quoting: double quotes, backticks in B | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `$n` placeholders, `Explain` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Type mapping: `serial`, `numeric(20,0)`, `varchar`/`text`, `timestamptz`, `bytea` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `[]byte` on `bytea`; `Bytea` value | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Typed arrays (`bigint[]` / `text[]`) | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `hstore` via `gorm:"type:hstore"` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `NullTime` round trip | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Vector text round trip and distance operators | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `Create` + `RETURNING` generated key | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Standard `ON CONFLICT` | ✅ | ✅ | ❌ server `0A000` | ❌ server `0A000` | ❌ server `0A000` | ⬜ | ⬜ |
| `ON DUPLICATE KEY UPDATE` dialect fallback | — | — | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Generated key read back from an upsert | ✅ | ✅ | ❌ server rejects `RETURNING` | ✅ | ✅ | ⬜ | ⬜ |
| `OnConflict{DoNothing:true}` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Transactions and savepoints | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `LIMIT` / `OFFSET` pagination | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `FOR UPDATE`, `FOR SHARE`, `FOR KEY SHARE`, `SKIP LOCKED` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `AutoMigrate` create, incremental, comment, idempotent second run | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Index introspection, rename and drop | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Error translation `23505` (`ErrDuplicatedKey`) | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Error translation `23503` / `23514` | ◐ | ◐ | ◐ | ◐ | ◐ | ⬜ | ⬜ |
| Prepared binary results with GORM `PrepareStmt` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `WithConn` + `DetectCapabilities` / `DetectVectorTypes` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `CopyIn` through `db.Transaction`; `COPY … TO STDOUT` via `WithConn` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `ExecuteMultiSearch` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| `NewListener` / `Listen` / `Unlisten` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Logical replication helpers through `db.DB()` | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Empty string semantics (A: NULL; others: empty string) | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |
| Bare `numeric` precision (B: rounds to `decimal(10,0)`; others keep fractional) | ✅ | ✅ | ✅ | ✅ | ✅ | ⬜ | ⬜ |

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
- **Error translation.** Only `23505` has a live case; `23503` and `23514` are covered by offline unit
  tests.

## Evidence

- Integration suite: `go test -tags=integration ./tests/integration -run OpenGauss -count=1`.
- Acceptance runner: `go run ./cmd/gorm-ogtest -target name=dsn ... -out gorm-ogtest-report.json`.
- The per-target counts and the exact SQL boundaries are recorded in
  [development.md](development.md#6-verification-matrix).
