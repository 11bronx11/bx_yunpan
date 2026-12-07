package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
)

func main() {
	dsn := env("POSTGRES_PRIMARY_DSN", env("POSTGRES_DSN", "postgres://yunpan:yunpan@127.0.0.1:5432/yunpan?sslmode=disable"))
	source := env("MIGRATIONS_SOURCE", "file://migrations")
	lane := "business"
	command := "up"
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "control" {
		lane = "control"
		dsn = os.Getenv("ASYNC_CONTROL_DSN")
		source = env("CONTROL_MIGRATIONS_SOURCE", "file://control-migrations")
		args = args[1:]
		if dsn == "" {
			fail("ASYNC_CONTROL_DSN is required", nil)
		}
	}
	if len(args) > 0 && args[0] == "ai" {
		lane = "ai"
		dsn = os.Getenv("AI_MIGRATION_DSN")
		source = env("AI_MIGRATIONS_SOURCE", "file://ai-migrations")
		args = args[1:]
		if dsn == "" {
			fail("AI_MIGRATION_DSN is required", nil)
		}
	}
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "up", "down-one", "version":
	default:
		fail("usage: migrate [control|ai] [up|down-one|version]", nil)
	}

	migrator, err := openMigrator(source, dsn, command, lane)
	if err != nil {
		fail("create migrator", err)
	}
	defer func() {
		sourceErr, databaseErr := migrator.Close()
		if sourceErr != nil || databaseErr != nil {
			slog.Warn("close migrator", "source_error", sourceErr, "database_error", databaseErr)
		}
	}()

	switch command {
	case "up":
		err = migrator.Up()
	case "down-one":
		err = migrator.Steps(-1)
	case "version":
		var dirty bool
		var version uint
		version, dirty, err = migrator.Version()
		if err == nil {
			fmt.Printf("version=%d dirty=%t\n", version, dirty)
		}
	}
	if err != nil && !errors.Is(err, migrate.ErrNoChange) {
		fail("run migration", err)
	}
	slog.Info("migration complete", "command", command)
}

func openMigrator(source, dsn, command, lane string) (*migrate.Migrate, error) {
	defaultSource := "file://migrations"
	if lane != "business" {
		defaultSource = "file://" + lane + "-migrations"
	}
	if source != defaultSource || command == "version" {
		return migrate.New(source, dsn)
	}

	u, err := url.Parse(dsn)
	if err != nil {
		return nil, err
	}
	driver, err := database.Open(dsn)
	if err != nil {
		return nil, err
	}
	baseline := &baselineMigrations{
		Driver:  driver,
		dsn:     migrate.FilterCustomQuery(u).String(),
		command: command,
		lane:    lane,
	}
	migrator, err := migrate.NewWithDatabaseInstance(source, u.Scheme, baseline)
	if err != nil {
		_ = driver.Close()
	}
	return migrator, err
}

type baselineMigrations struct {
	database.Driver
	dsn     string
	command string
	lane    string
}

// Up and Steps already hold the migration driver's advisory lock when they read Version.
func (m *baselineMigrations) Version() (int, bool, error) {
	version, dirty, err := m.Driver.Version()
	if err != nil || dirty || version == database.NilVersion {
		return version, dirty, err
	}

	db, err := sql.Open("postgres", m.dsn)
	if err != nil {
		return version, false, err
	}
	defer db.Close()
	if m.lane != "business" {
		return m.directBaseline(db, version)
	}
	const baselineVersion, legacyVersion = 7, 39
	var identity, media, legacy bool
	err = db.QueryRow(`
		SELECT to_regclass(format('%I.user_quota_usage', current_schema())) IS NOT NULL,
		       to_regclass(format('%I.media_read_versions', current_schema())) IS NOT NULL,
		       to_regclass(format('%I.ai_split_cutovers', current_schema())) IS NOT NULL
		        OR to_regclass(format('%I.ai_documents', current_schema())) IS NOT NULL
	`).Scan(&identity, &media, &legacy)
	if err != nil {
		return version, false, err
	}
	if !identity || (version >= baselineVersion && !media) || (legacy && !media) {
		return version, false, fmt.Errorf("upgrade the business schema to version %d with its original migration files first", legacyVersion)
	}
	if m.command == "down-one" && (version == legacyVersion || (legacy && version <= baselineVersion)) {
		return version, false, errors.New("this business schema was created with a different set of migration files")
	}
	if version == legacyVersion {
		if err := m.SetVersion(baselineVersion, false); err != nil {
			return version, false, err
		}
		return baselineVersion, false, nil
	}
	return version, false, nil
}

func (m *baselineMigrations) directBaseline(db *sql.DB, version int) (int, bool, error) {
	baselineVersion, legacyVersion := 3, 7
	currentQuery := `SELECT EXISTS (SELECT 1 FROM pg_constraint
		WHERE conrelid='control_settings'::regclass AND conname='control_settings_protocol_check')`
	validQuery := `SELECT EXISTS (SELECT 1 FROM control_settings WHERE key='coordination_protocol' AND value='v3')
		AND NOT EXISTS (SELECT 1 FROM tasks WHERE protocol_version<>3)`
	if m.lane == "ai" {
		baselineVersion, legacyVersion = 5, 13
		currentQuery = `SELECT to_regprocedure(format('%I.fence_ai_publication_writer()', current_schema())) IS NOT NULL`
		validQuery = `SELECT NOT EXISTS (SELECT 1 FROM ai_objects WHERE writer_protocol<>3)`
	}
	var current bool
	if err := db.QueryRow(currentQuery).Scan(&current); err != nil {
		return version, false, err
	}
	if current {
		return version, false, nil
	}
	if version != legacyVersion && version != baselineVersion {
		return version, false, fmt.Errorf("upgrade the %s database to its final schema with the matching release first", m.lane)
	}
	if m.command == "down-one" {
		return version, false, fmt.Errorf("the %s database was created with a different set of migration files", m.lane)
	}
	var valid bool
	if err := db.QueryRow(validQuery).Scan(&valid); err != nil {
		return version, false, err
	}
	if !valid {
		return version, false, fmt.Errorf("the %s database still contains v1/v2 state; preserve it with the matching release", m.lane)
	}
	if version == legacyVersion {
		if err := m.SetVersion(baselineVersion, false); err != nil {
			return version, false, err
		}
	}
	return baselineVersion, false, nil
}

func env(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}

func fail(message string, err error) {
	slog.Error(message, "error", err)
	os.Exit(1)
}
