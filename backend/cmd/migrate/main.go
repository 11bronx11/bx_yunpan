package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"time"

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

	if command == "up" && (lane == "business" || lane == "ai") {
		configured, err := taskPlanDSN(dsn)
		if err != nil {
			fail("invalid migration database URL", nil)
		}
		dsn = configured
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

func taskPlanDSN(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	settings := []struct {
		name, env    string
		defaultValue time.Duration
	}{
		{"bx.task_lifetime", "ASYNC_TASK_LIFETIME", 24 * time.Hour},
		{"bx.output_safety", "ASYNC_OUTPUT_SAFETY", time.Hour},
		{"bx.gc_delay", "OBJECT_GC_DELAY", 24 * time.Hour},
	}
	query := u.Query()
	for _, setting := range settings {
		value, err := time.ParseDuration(os.Getenv(setting.env))
		if err != nil {
			value = setting.defaultValue
		}
		query.Set(setting.name, fmt.Sprintf("%.6fs", value.Seconds()))
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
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
	const baselineVersion, legacyVersion, directVersion, latestVersion = 7, 39, 8, 11
	var identity, media, legacy, latest bool
	err = db.QueryRow(`
		SELECT to_regclass(format('%I.user_quota_usage', current_schema())) IS NOT NULL,
		       to_regclass(format('%I.media_read_versions', current_schema())) IS NOT NULL,
		       to_regclass(format('%I.ai_split_cutovers', current_schema())) IS NOT NULL
		        OR to_regclass(format('%I.ai_documents', current_schema())) IS NOT NULL,
		       to_regclass(format('%I.async_private_outputs',current_schema())) IS NOT NULL
	`).Scan(&identity, &media, &legacy, &latest)
	if err != nil {
		return version, false, err
	}
	if (version >= directVersion && version <= latestVersion && !latest) || !identity || (version >= baselineVersion && !media) || (legacy && !media) {
		return version, false, fmt.Errorf("upgrade the business schema to version %d with its original migration files first", legacyVersion)
	}
	if m.command == "down-one" && (version == legacyVersion || (legacy && version <= baselineVersion)) {
		return version, false, errors.New("this business schema was created with a different set of migration files")
	}
	if m.command == "up" && (version == 6 || version == baselineVersion || version == legacyVersion) {
		if err := alignSchema(db, "business"); err != nil {
			return version, false, err
		}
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
	baselineVersion, legacyVersion, directVersion, latestVersion := 3, 7, 4, 7
	latestMarker := `to_regclass(format('%I.task_chains', current_schema())) IS NOT NULL`
	baselineMarker := `to_regclass(format('%I.control_settings', current_schema())) IS NULL
		OR EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid=to_regclass(format('%I.control_settings', current_schema()))
			AND conname='control_settings_protocol_check')`
	finalMarker := `EXISTS (SELECT 1 FROM pg_attribute
		WHERE attrelid=to_regclass(format('%I.ai_job_task_links', current_schema()))
		  AND attname='completion_refs' AND NOT attisdropped)`
	if m.lane == "ai" {
		baselineVersion, legacyVersion, directVersion, latestVersion = 5, 13, 6, 7
		latestMarker = `to_regclass(format('%I.ai_task_outbox', current_schema())) IS NOT NULL`
		baselineMarker = `to_regclass(format('%I.ai_migration_runs', current_schema())) IS NULL`
		finalMarker = `to_regclass(format('%I.ai_summary_nodes', current_schema())) IS NOT NULL
			AND to_regclass(format('%I.ai_read_versions', current_schema())) IS NOT NULL`
	}
	var baseline, final, latest bool
	if err := db.QueryRow("SELECT "+baselineMarker+", "+finalMarker+", "+latestMarker).Scan(&baseline, &final, &latest); err != nil {
		return version, false, err
	}
	partial := baseline && version >= 1 && version < baselineVersion
	if !partial && !(final && (version == baselineVersion || version == legacyVersion)) && !(latest && version >= directVersion && version <= latestVersion) {
		return version, false, fmt.Errorf("upgrade the %s database to its final schema with the matching release first", m.lane)
	}
	if m.command == "down-one" {
		if !baseline || version > latestVersion {
			return version, false, fmt.Errorf("the %s database was created with a different set of migration files", m.lane)
		}
		return version, false, nil
	}
	if err := alignSchema(db, m.lane); err != nil {
		return version, false, err
	}
	if version == legacyVersion && !latest {
		if err := m.SetVersion(baselineVersion, false); err != nil {
			return version, false, err
		}
		return baselineVersion, false, nil
	}
	return version, false, nil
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
