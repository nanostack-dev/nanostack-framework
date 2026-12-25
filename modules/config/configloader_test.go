package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type TestAppConfig struct {
	Database struct {
		Password string `yaml:"password"`
	} `yaml:"database"`
	SecretKey string `yaml:"secret_key"`
}

func TestConfigLoaderFileFallback(t *testing.T) {
	tempDir := t.TempDir()

	// 1. Test case: Explicit ${file:ENV_VAR} placeholder reading a secret file
	secretFilePath := filepath.Join(tempDir, "db_password")
	err := os.WriteFile(secretFilePath, []byte("  my-super-secret-password \n\n"), 0600)
	require.NoError(t, err)

	configPath := filepath.Join(tempDir, "application.yaml")
	configYAML := `
app:
  database:
    password: ${file:DB_PASSWORD_FILE}
  secret_key: ${SECRET_KEY:default-key}
`
	err = os.WriteFile(configPath, []byte(configYAML), 0600)
	require.NoError(t, err)

	t.Setenv("DB_PASSWORD_FILE", secretFilePath)

	loader := NewConfigLoader()
	err = loader.Init(configPath, tempDir)
	require.NoError(t, err)

	var appConfig TestAppConfig
	err = loader.LoadConfig("app", &appConfig)
	require.NoError(t, err)
	assert.Equal(t, "my-super-secret-password", appConfig.Database.Password)
	assert.Equal(t, "default-key", appConfig.SecretKey)
}

func TestConfigLoaderFileFallbackErrors(t *testing.T) {
	tempDir := t.TempDir()

	configPath := filepath.Join(tempDir, "application.yaml")
	configYAML := `
app:
  database:
    password: ${file:DB_PASSWORD_FILE}
  secret_key: ${SECRET_KEY}
`
	err := os.WriteFile(configPath, []byte(configYAML), 0600)
	require.NoError(t, err)

	// Test case: Missing required environment variable entirely (and no default value)
	loader := NewConfigLoader()
	err = loader.Init(configPath, tempDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing required environment variables")

	// Test case: File path does not exist
	t.Setenv("DB_PASSWORD_FILE", "/nonexistent/path/to/secret")
	t.Setenv("SECRET_KEY", "some-key")
	loader2 := NewConfigLoader()
	err = loader2.Init(configPath, tempDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read secret file for DB_PASSWORD_FILE")
}

func TestLoadConfigMissingKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "application.yaml")
	if err := os.WriteFile(path, []byte("core:\n  environment: test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewConfigLoader()
	if err := loader.Init(path, t.TempDir()); err != nil {
		t.Fatal(err)
	}

	err := loader.LoadConfig("skills", &struct{}{})

	// Consumers compare the message, so it stays word for word.
	if !errors.Is(err, ErrKeyNotFound) || err.Error() != `configuration key "skills" not found` {
		t.Fatalf("LoadConfig of a missing key = %v, want ErrKeyNotFound with its message", err)
	}
}
