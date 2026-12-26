//go:build nanogen

package nanoexample

import (
	"github.com/nanostack-dev/nanostack-framework/core/logging"
	"github.com/nanostack-dev/nanostack-framework/core/nano"
	"github.com/nanostack-dev/nanostack-framework/http/nanoserver"
	"github.com/nanostack-dev/nanostack-framework/otel/nanotrace"
	"github.com/nanostack-dev/nanostack-framework/s3/nanos3"
)

var App = nano.Manifest("nanoexample",
	logging.Module,
	nanotrace.Module,
	nanos3.Module,
	nanoserver.Module,
	nano.Providers(NewHandler),
)
