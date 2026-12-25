package pglock_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/nanostack-framework/modules/config" //nolint:staticcheck // the legacy loader this module reads; deleted with fx
	"github.com/nanostack-dev/nanostack-framework/modules/pglock"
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

func TestProvideConfig(t *testing.T) {
	defaults := pglock.Config{
		TableName: "pglock_locks", AutoCreateTable: true,
		LeaseDuration: 10 * time.Second, HeartbeatFrequency: time.Second, TestOnStartup: true,
	}
	with := func(change func(*pglock.Config)) pglock.Config {
		cfg := defaults
		change(&cfg)
		return cfg
	}
	for _, tc := range []struct {
		name string
		yaml string
		want pglock.Config
	}{
		{"no section", "core:\n  environment: test\n", defaults},
		{"empty section", "pglock:\n", defaults},
		{"every field set", `
pglock:
  tableName: "pglock_locks"
  autoCreateTable: true
  leaseDuration: "10s"
  heartbeatFrequency: "1s"
  testOnStartup: true
`, defaults},
		{
			"one field set", "pglock:\n  leaseDuration: 30s\n",
			with(func(c *pglock.Config) { c.LeaseDuration = 30 * time.Second }),
		},
		{
			"false booleans", "pglock:\n  autoCreateTable: false\n  testOnStartup: false\n",
			with(func(c *pglock.Config) { c.AutoCreateTable, c.TestOnStartup = false, false }),
		},
		{
			"zero durations and an empty table", "pglock:\n  tableName: \"\"\n  leaseDuration: 0s\n  heartbeatFrequency: 0s\n",
			with(func(c *pglock.Config) { c.TableName, c.LeaseDuration, c.HeartbeatFrequency = "", 0, 0 }),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pglock.ProvideConfig(loaderFor(t, tc.yaml))
			if err != nil || got != tc.want {
				t.Fatalf("ProvideConfig = (%+v, %v), want %+v", got, err, tc.want)
			}
		})
	}
}

func TestProvideConfigRefusesAMalformedValue(t *testing.T) {
	for name, yaml := range map[string]string{
		"duration without a unit": "pglock:\n  leaseDuration: 30\n",
		"unparsable duration":     "pglock:\n  leaseDuration: soon\n",
		"non-boolean":             "pglock:\n  testOnStartup: sometimes\n",
		"section is not a map":    "pglock: off\n",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := pglock.ProvideConfig(loaderFor(t, yaml))
			if err == nil || !strings.Contains(err.Error(), "pglock") {
				t.Fatalf("ProvideConfig = (%+v, %v), want an error naming pglock", got, err)
			}
		})
	}
}
