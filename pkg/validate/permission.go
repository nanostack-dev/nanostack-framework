package validate

import (
	"reflect"
	"regexp"
	"strings"

	"github.com/go-playground/validator/v10"
)

const expectedPermissionParts = 2

var permissionPartPattern = regexp.MustCompile(`^[a-z0-9-_]+$`)

// IsValidPermissionName validates permission names in the resource:action format.
func IsValidPermissionName(fl validator.FieldLevel) bool {
	permissionName, ok := reflect.TypeAssert[string](fl.Field())
	if !ok {
		return false
	}
	return IsPermissionName(permissionName)
}

// IsPermissionName validates a raw permission name without requiring validator.FieldLevel.
func IsPermissionName(permissionName string) bool {
	parts := strings.Split(permissionName, ":")
	if len(parts) != expectedPermissionParts {
		return false
	}
	return permissionPartPattern.MatchString(parts[0]) && permissionPartPattern.MatchString(parts[1])
}
