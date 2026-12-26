// Package nanogen declares the inputs of nanoexample's code generation. It has
// none that nanostack gen does not discover.
package nanogen

import "github.com/nanostack-dev/nanostack-framework/core/nano/project"

// Project is read from source by nanostack gen; nothing calls it.
var Project = project.Project{} //nolint:gochecknoglobals // a declaration nanostack gen reads, like nano.Manifest
