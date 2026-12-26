package nanoexample

import (
	"net/http"

	"github.com/nanostack-dev/nanostack-framework/core/log"
	"github.com/nanostack-dev/nanostack-framework/core/nano"
	"github.com/nanostack-dev/nanostack-framework/http/nanoserver"
	"github.com/nanostack-dev/nanostack-framework/otel/nanotrace"
	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

type Config struct {
	App     nano.AppConfig    `config:"app"`
	Log     log.Settings      `config:"log"`
	Tracing nanotrace.Config  `config:"tracing"`
	Storage nanos3.Config     `config:"storage"`
	HTTP    nanoserver.Config `config:"http"`
}

// NewHandler stands for the service's own code that takes the bucket.
func NewHandler(_ *nanos3.Bucket) http.Handler { return http.NotFoundHandler() }
