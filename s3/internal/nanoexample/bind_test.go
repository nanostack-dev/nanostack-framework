package nanoexample

import (
	"testing"

	"github.com/nanostack-dev/nanostack-framework/core/config"
	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

func TestBindFromEnvironment(t *testing.T) {
	src, err := config.NewSources(config.EnvMap(map[string]string{
		"STORAGE_ENDPOINT": "http://localhost:7070", "STORAGE_BUCKET": "files",
		"STORAGE_ACCESS_KEY_ID": "id", "STORAGE_SECRET_ACCESS_KEY": "pw",
	}))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Bind(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	want := nanos3.DefaultConfig()
	want.Endpoint, want.Bucket, want.AccessKeyID = "http://localhost:7070", "files", "id"
	want.SecretAccessKey = cfg.Storage.SecretAccessKey
	if cfg.Storage != want || cfg.Storage.SecretAccessKey.Reveal() != "pw" {
		t.Fatalf("Storage = %+v, want %+v", cfg.Storage, want)
	}
}
