package migrations_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nanostack-dev/nanostack-framework/modules/config" //nolint:staticcheck // the legacy loader this module reads; deleted with fx
	"github.com/nanostack-dev/nanostack-framework/modules/migrations"
)

func loaderFor(t *testing.T, yaml string) config.Loader {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "application.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := config.NewConfigLoader()
	if err := loader.Init(path, dir); err != nil {
		t.Fatal(err)
	}
	return loader
}

func TestProvideMigrationConfig(t *testing.T) {
	defaults := migrations.MigrationConfig{BasePath: "./migrations", Enabled: true, Validate: true}
	for _, tc := range []struct {
		name string
		yaml string
		want migrations.MigrationConfig
	}{
		{"no section", "core:\n  environment: test\n", defaults},
		{"empty section", "migrations:\n", defaults},
		{"no forced version", `
migrations:
  enabled: true
  basePath: "${MIGRATIONS_CONFIG_TEST_PATH:./migrations}"
  validate: true
  autoFixDirty: true
`, migrations.MigrationConfig{BasePath: "./migrations", Enabled: true, Validate: true, AutoFixDirty: true}},
		{"false and zero values", `
migrations:
  enabled: false
  basePath: ./sql
  validate: false
  autoFixDirty: false
  forceVersion: 0
`, migrations.MigrationConfig{BasePath: "./sql"}},
		{
			"keys of another module in the section", "migrations:\n  base_path: ./sql\n  auto_fix_dirty: true\n",
			defaults,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := migrations.ProvideMigrationConfig(loaderFor(t, tc.yaml))
			if err != nil || got != tc.want {
				t.Fatalf("ProvideMigrationConfig = (%+v, %v), want %+v", got, err, tc.want)
			}
		})
	}
}

func TestProvideMigrationConfigRefusesAMalformedValue(t *testing.T) {
	for name, yaml := range map[string]string{
		"non-boolean":      "migrations:\n  enabled: nope\n",
		"negative version": "migrations:\n  forceVersion: -1\n",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := migrations.ProvideMigrationConfig(loaderFor(t, yaml))
			if err == nil || !strings.Contains(err.Error(), "migrations") {
				t.Fatalf("ProvideMigrationConfig = (%+v, %v), want an error naming migrations", got, err)
			}
		})
	}
}
