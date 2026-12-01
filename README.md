# gorm-opengauss

An openGauss database driver for [GORM](https://gorm.io), built on
[go-opengauss](https://github.com/cocosip/go-opengauss) (the `database/sql` driver).

> **Status: repository skeleton and design only.** No Go code has been written yet. The API shown here is
> the planned contract from [docs/design.md](docs/design.md); it is not a verified claim until
> [docs/development.md](docs/development.md) marks the corresponding task `✅` and a live acceptance run is
> recorded.

## Requirements

| Item | Baseline |
| --- | --- |
| Go | 1.26.0 for the module; CI builds with a 1.27.x toolchain |
| GORM | `gorm.io/gorm` v1.31.2 |
| Driver | `github.com/cocosip/go-opengauss` v0.1.0 |
| Server | openGauss 7.x is the first target; 6.x and 5.x are planned acceptance targets |
| CGO | Not required; the driver is pure Go |

## Intended usage

```go
import (
    "gorm.io/gorm"
    "github.com/cocosip/gorm-opengauss"
)

dsn := "host=127.0.0.1 port=5432 user=app password=secret dbname=app sslmode=disable"

db, err := gorm.Open(opengauss.Open(dsn), &gorm.Config{})
```

`sslmode` is passed explicitly on purpose: the underlying driver defaults to `prefer` and never downgrades
the caller's transport policy.

Planned scope, in short: PostgreSQL-dialect SQL (`$n` placeholders, double-quoted identifiers,
`INSERT ... RETURNING` for generated keys, native `ON CONFLICT`, `LIMIT`/`OFFSET`, `FOR SHARE`), an
openGauss-aware Migrator, and SQLSTATE error translation. Known boundaries are listed in
[docs/design.md](docs/design.md): `bytea` needs the `Bytea` value type, exact decimals and JSON arrive as
text, and the driver has no `LastInsertId`.

## Documentation

- [Design](docs/design.md): driver capability boundaries, `Initialize`, SQL generation, type mapping,
  Migrator, error translation, CI/CD, milestones, risks
- [Development plan and progress](docs/development.md): tasks, dependencies, acceptance status, and the
  verification matrix that records what has actually passed against a live server
- `docs/compatibility.md`: feature × server version × compatibility mode matrix (planned, task G52)

## License

MIT. See [LICENSE](LICENSE).
