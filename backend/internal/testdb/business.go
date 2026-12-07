// Package testdb provides dedicated, migrated schemas for integration fixtures.
package testdb

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func Business(t *testing.T) *gorm.DB { return database(t, "TEST_POSTGRES_DSN", "migrations") }
func AI(t *testing.T) *gorm.DB       { return database(t, "TEST_AI_POSTGRES_DSN", "ai-migrations") }
func Control(t *testing.T) *gorm.DB {
	return database(t, "TEST_CONTROL_POSTGRES_DSN", "control-migrations")
}

func LegacyControl(t *testing.T) *gorm.DB {
	t.Helper()
	return scopedDatabase(t, "TEST_CONTROL_POSTGRES_DSN", LegacyMigrations(t, "control-migrations"), "-c bx.coordination_protocol=v2")
}

func LegacyMigrations(t *testing.T, directory string) string {
	t.Helper()
	root := os.Getenv("TEST_LEGACY_SCHEMA_DIR")
	if root == "" {
		t.Skip("TEST_LEGACY_SCHEMA_DIR requires the original control and AI migration directories")
	}
	return filepath.Join(root, directory)
}

func LegacyBusiness(t *testing.T) *gorm.DB {
	t.Helper()
	dir := os.Getenv("TEST_LEGACY_MIGRATIONS_DIR")
	if dir == "" {
		t.Skip("TEST_LEGACY_MIGRATIONS_DIR requires the original business migrations")
	}
	return scopedDatabase(t, "TEST_LEGACY_POSTGRES_DSN", dir, "")
}

func database(t *testing.T, envKey, migrations string) *gorm.DB {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return scopedDatabase(t, envKey, filepath.Join(filepath.Dir(file), "../..", migrations), "-c bx.coordination_protocol=v3 -c bx.ai_protocol=v3")
}

func scopedDatabase(t *testing.T, envKey, migrations, options string) *gorm.DB {
	t.Helper()
	dsn := os.Getenv(envKey)
	if dsn == "" {
		t.Skip(envKey + " is not set")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal("test database unavailable")
	}
	schema := "test_" + uuid.NewString()[:8]
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" {
		t.Fatal("dedicated test DSN must be a PostgreSQL URL")
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	q.Set("options", options)
	u.RawQuery = q.Encode()
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{TranslateError: true, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(8)
	t.Cleanup(func() {
		pool.Close()
		if err := admin.Exec(`DROP SCHEMA "` + schema + `" CASCADE`).Error; err != nil {
			t.Error(err)
		}
		ap, _ := admin.DB()
		ap.Close()
	})
	paths, err := filepath.Glob(filepath.Join(migrations, "*.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatalf("no migrations in %s", migrations)
	}
	sort.Strings(paths)
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(string(b)).Error; err != nil {
			t.Fatalf("migration %s: %v", filepath.Base(path), err)
		}
	}
	return db
}
