package migrate

import (
	"database/sql"
	"embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// RunMigrations applies all pending migrations to the database.
// Returns error if any migration fails.
func RunMigrations(db *sql.DB) error {
	tmpDir, err := writeMigrationsToTemp()
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	driver, err := postgres.WithInstance(db, &postgres.Config{})
	if err != nil {
		return fmt.Errorf("create postgres driver: %w", err)
	}

	m, err := migrate.NewWithDatabaseInstance(
		"file://"+tmpDir,
		"postgres",
		driver,
	)
	if err != nil {
		return fmt.Errorf("create migrate instance: %w", err)
	}
	defer func() {
		srcErr, dbErr := m.Close()
		if srcErr != nil {
			slog.Warn("migration source close error", "error", srcErr)
		}
		if dbErr != nil {
			slog.Warn("migration db close error", "error", dbErr)
		}
	}()

	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		return fmt.Errorf("apply migrations: %w", err)
	}

	slog.Info("migrations applied successfully")
	return nil
}

// MigrationStatus returns the current migration version and dirty state.
func MigrationStatus(db *sql.DB) (version uint, dirty bool, err error) {
	tmpDir, err := writeMigrationsToTemp()
	if err != nil {
		return 0, false, err
	}
	defer os.RemoveAll(tmpDir)

	driver, err := postgres.WithInstance(db, &postgres.Config{})
	if err != nil {
		return 0, false, fmt.Errorf("create postgres driver: %w", err)
	}

	m, err := migrate.NewWithDatabaseInstance(
		"file://"+tmpDir,
		"postgres",
		driver,
	)
	if err != nil {
		return 0, false, fmt.Errorf("create migrate instance: %w", err)
	}
	defer func() {
		_, _ = m.Close()
	}()

	v, d, err := m.Version()
	if err != nil && err != migrate.ErrNilVersion {
		return 0, false, fmt.Errorf("get version: %w", err)
	}
	return v, d, nil
}

// ListMigrations returns all available migrations with their status.
func ListMigrations(db *sql.DB) ([]MigrationInfo, error) {
	// First get the current version and dirty state
	tmpDir, err := writeMigrationsToTemp()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	driver, err := postgres.WithInstance(db, &postgres.Config{})
	if err != nil {
		return nil, fmt.Errorf("create postgres driver: %w", err)
	}

	m, err := migrate.NewWithDatabaseInstance(
		"file://"+tmpDir,
		"postgres",
		driver,
	)
	if err != nil {
		return nil, fmt.Errorf("create migrate instance: %w", err)
	}
	defer func() {
		_, _ = m.Close()
	}()

	currentVersion, dirty, _ := m.Version()

	// Parse all migration files
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		return nil, fmt.Errorf("read migrations dir: %w", err)
	}

	var migrations []MigrationInfo
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		parts := strings.SplitN(e.Name(), "_", 2)
		if len(parts) != 2 {
			continue
		}
		version := parts[0]
		name := strings.TrimSuffix(parts[1], ".up.sql")

		v, err := parseVersion(version)
		if err != nil {
			continue
		}

		migrations = append(migrations, MigrationInfo{
			Version: v,
			Name:    name,
		})
	}

	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].Version < migrations[j].Version
	})

	for i := range migrations {
		if migrations[i].Version <= currentVersion {
			migrations[i].Applied = true
		}
		if dirty && migrations[i].Version == currentVersion {
			migrations[i].Dirty = true
		}
	}

	return migrations, nil
}

func writeMigrationsToTemp() (string, error) {
	tmpDir, err := os.MkdirTemp("", "migrations-*")
	if err != nil {
		return "", fmt.Errorf("create temp dir: %w", err)
	}

	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		os.RemoveAll(tmpDir)
		return "", fmt.Errorf("read migrations dir: %w", err)
	}

	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".up.sql") && !strings.HasSuffix(e.Name(), ".down.sql") {
			continue
		}
		content, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			os.RemoveAll(tmpDir)
			return "", fmt.Errorf("read migration file %s: %w", e.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(tmpDir, e.Name()), content, 0644); err != nil {
			os.RemoveAll(tmpDir)
			return "", fmt.Errorf("write migration file %s: %w", e.Name(), err)
		}
	}

	return tmpDir, nil
}

type MigrationInfo struct {
	Version uint
	Name    string
	Applied bool
	Dirty   bool
}

func parseVersion(s string) (uint, error) {
	var v uint
	_, err := fmt.Sscanf(s, "%d", &v)
	return v, err
}
