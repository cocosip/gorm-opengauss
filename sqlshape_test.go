package opengauss

import (
	"strings"
	"testing"

	obdriver "github.com/cocosip/go-opengauss"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// arrayModel carries the driver's typed array values. The column type is the
// tag: GORM hands a custom tag to DataTypeOf verbatim.
type arrayModel struct {
	ID    uint64               `gorm:"primaryKey"`
	Nums  obdriver.Int64Array  `gorm:"type:bigint[]"`
	Names obdriver.StringArray `gorm:"type:text[]"`
}

func (arrayModel) TableName() string { return "og_arrays" }

func TestDataTypeOfPassesArrayTagsThrough(t *testing.T) {
	parsed := requireSchema(t, &arrayModel{})
	dialector := &Dialector{Config: &Config{}}

	cases := map[string]string{
		"Nums":  "bigint[]",
		"Names": "text[]",
	}
	for field, want := range cases {
		if got := dialector.DataTypeOf(parsed.LookUpField(field)); got != want {
			t.Fatalf("DataTypeOf(%s) = %q, want %q", field, got, want)
		}
	}
}

func TestDryRunStatementShapes(t *testing.T) {
	db, _, _ := openStubDB(t, "", "")

	cases := []struct {
		name  string
		build func(*gorm.DB) *gorm.DB
		want  []string
	}{
		{
			name: "select with pagination",
			build: func(tx *gorm.DB) *gorm.DB {
				var users []user
				return tx.Where("name = ?", "alice").Order("id").Limit(2).Offset(1).Find(&users)
			},
			want: []string{`SELECT * FROM "og_users" WHERE name = $1 ORDER BY id LIMIT $2 OFFSET $3`},
		},
		{
			name: "select for update",
			build: func(tx *gorm.DB) *gorm.DB {
				var users []user
				return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Find(&users)
			},
			want: []string{`SELECT * FROM "og_users" FOR UPDATE`},
		},
		{
			name: "update",
			build: func(tx *gorm.DB) *gorm.DB {
				return tx.Model(&user{}).Where("id = ?", 1).Updates(map[string]any{"age": 2})
			},
			want: []string{`UPDATE "og_users" SET "age"=$1 WHERE id = $2`},
		},
		{
			name: "delete",
			build: func(tx *gorm.DB) *gorm.DB {
				return tx.Delete(&user{}, 1)
			},
			want: []string{`DELETE FROM "og_users" WHERE "og_users"."id" = $1`},
		},
		{
			name: "batch insert",
			build: func(tx *gorm.DB) *gorm.DB {
				rows := []user{{Name: "a"}, {Name: "b"}}
				return tx.Create(&rows)
			},
			want: []string{`INSERT INTO "og_users"`, `VALUES (`, `,`, `RETURNING "id"`},
		},
		{
			name: "array insert",
			build: func(tx *gorm.DB) *gorm.DB {
				return tx.Create(&arrayModel{
					Nums:  obdriver.Int64Array{1, 2},
					Names: obdriver.StringArray{"a"},
				})
			},
			want: []string{`INSERT INTO "og_arrays"`, `"nums","names"`, `RETURNING "id"`},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result := testCase.build(dryRun(db))
			if result.Error != nil {
				t.Fatalf("build: %v", result.Error)
			}
			sql := result.Statement.SQL.String()
			for _, want := range testCase.want {
				if !strings.Contains(sql, want) {
					t.Fatalf("SQL %q does not contain %q", sql, want)
				}
			}
		})
	}
}
