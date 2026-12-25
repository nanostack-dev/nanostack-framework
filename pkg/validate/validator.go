package validate

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/go-playground/validator/v10"
	"github.com/go-playground/validator/v10/non-standard/validators"
	en_translations "github.com/go-playground/validator/v10/translations/en"
)

// StructValidator encapsulates go-playground/validator instance with custom rules and translations.
type StructValidator struct {
	val        *validator.Validate
	translator ut.Translator
}

// NewStructValidator constructs and registers custom validations and translations.
func NewStructValidator() (*StructValidator, error) {
	v := validator.New()

	v.RegisterTagNameFunc(func(fld reflect.StructField) string {
		name, _, _ := strings.Cut(fld.Tag.Get("json"), ",")
		if name == "-" {
			return ""
		}
		return name
	})

	enLocal := en.New()
	uni := ut.New(enLocal, enLocal)
	translator, found := uni.GetTranslator("en")
	if !found {
		return nil, fmt.Errorf("translator not found")
	}

	err := en_translations.RegisterDefaultTranslations(v, translator)
	if err != nil {
		return nil, fmt.Errorf("failed to register default translations: %w", err)
	}

	for _, rule := range []struct {
		tag     string
		fn      validator.Func
		message string // {0} is the field, {1} is param
		param   string
	}{
		{"strongpassword", IsStrongPassword, "Password must contain at least one uppercase letter, " +
			"one lowercase letter, one digit, and one special character", ""},
		{"notblank", validators.NotBlank, "{0} cannot be blank", ""},
		{"permission_name", IsValidPermissionName, "{0} must follow the format 'resource:action' " +
			"using only lowercase letters, numbers, dashes, and underscores", ""},
		// The translator refuses literal braces in a message, so {{baseUrl}} is a parameter.
		{"request_url", IsValidRequestURL, "{0} must be a valid URL or use a template variable like {1}",
			"{{baseUrl}}/path"},
	} {
		if err := v.RegisterValidation(rule.tag, rule.fn); err != nil {
			return nil, fmt.Errorf("failed to register %s validation: %w", rule.tag, err)
		}
		if err := v.RegisterTranslation(rule.tag, translator, func(ut ut.Translator) error {
			return ut.Add(rule.tag, rule.message, true)
		}, func(ut ut.Translator, fe validator.FieldError) string {
			t, err := ut.T(rule.tag, fe.Field(), rule.param)
			if err != nil {
				return fe.Error()
			}
			return t
		}); err != nil {
			return nil, fmt.Errorf("failed to register %s translation: %w", rule.tag, err)
		}
	}

	return &StructValidator{
		val:        v,
		translator: translator,
	}, nil
}
