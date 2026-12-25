package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"

	"github.com/joho/godotenv"
	"gopkg.in/yaml.v3"
)

// ErrKeyNotFound is the error that LoadConfig wraps when the file has no such
// section. A module with defaults for every field ignores this error only.
var ErrKeyNotFound = errors.New("not found")

type Loader interface {
	Init(configPath string, dotEnvPath string) error
	LoadConfig(configKey string, cfg any) error
	MustLoadConfig(configKey string, cfg any)
	Clean()
}

type LoaderImpl struct {
	nanostackConfig map[string]any
	configRegistry  map[string]any
}

func NewConfigLoader() *LoaderImpl {
	return &LoaderImpl{configRegistry: make(map[string]any)}
}

func (c *LoaderImpl) Init(configPath string, dotEnvPath string) error {
	c.nanostackConfig = make(map[string]any)

	envFile := os.Getenv("ENV_FILE")
	if envFile == "" {
		envFile = filepath.Join(dotEnvPath, ".env")
	}
	if _, statErr := os.Stat(envFile); statErr == nil {
		if loadErr := godotenv.Load(envFile); loadErr != nil {
			return fmt.Errorf("error loading .env file: %w", loadErr)
		}
	}

	re := regexp.MustCompile(`\$\{([^}\s]+)\}`)
	data, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("failed to read config file %s: %w", configPath, err)
	}
	processedData, err := c.replacePlaceholders(string(data), re)
	if err != nil {
		return fmt.Errorf("error processing placeholders in %s: %w", configPath, err)
	}
	if err := yaml.Unmarshal([]byte(processedData), &c.nanostackConfig); err != nil {
		return fmt.Errorf("failed to parse YAML in %s: %w", configPath, err)
	}
	return nil
}

// replacePlaceholders substitutes every ${...} reference in data. It resolves
// the whole document before failing so that one run reports every unresolved
// variable, rather than sending the operator back for one name at a time.
func (c *LoaderImpl) replacePlaceholders(data string, re *regexp.Regexp) (string, error) {
	var unresolved []string
	var errs []error
	result := re.ReplaceAllStringFunc(data, func(match string) string {
		p := parsePlaceholder(re.FindStringSubmatch(match)[1])
		value, err := p.resolve()
		switch {
		case errors.Is(err, errPlaceholderUnresolved):
			unresolved = append(unresolved, p.varName)
		case err != nil:
			errs = append(errs, err)
		}
		return value
	})
	if len(errs) > 0 {
		return "", errors.Join(errs...)
	}
	if len(unresolved) > 0 {
		return "", fmt.Errorf("missing required environment variables: %v", unresolved)
	}
	return result, nil
}

func (c *LoaderImpl) LoadConfig(configKey string, cfg any) error {
	if cached, exists := c.configRegistry[configKey]; exists {
		reflect.ValueOf(cfg).Elem().Set(reflect.ValueOf(cached))
		return nil
	}
	subConfig, exists := c.nanostackConfig[configKey]
	if !exists {
		return fmt.Errorf("configuration key %q %w", configKey, ErrKeyNotFound)
	}
	subConfigYAML, err := yaml.Marshal(subConfig)
	if err != nil {
		return fmt.Errorf("failed to marshal sub-config: %w", err)
	}
	if err := yaml.Unmarshal(subConfigYAML, cfg); err != nil {
		return fmt.Errorf("failed to unmarshal config: %w", err)
	}
	if err := c.validateConfig(cfg); err != nil {
		return fmt.Errorf("config validation failed: %w", err)
	}
	c.configRegistry[configKey] = reflect.ValueOf(cfg).Elem().Interface()
	return nil
}

func (c *LoaderImpl) MustLoadConfig(configKey string, cfg any) {
	if err := c.LoadConfig(configKey, cfg); err != nil {
		panic(fmt.Sprintf("failed to load required config %q: %v", configKey, err))
	}
}

func (c *LoaderImpl) validateConfig(configStruct any) error {
	v := reflect.ValueOf(configStruct)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return errors.New("configStruct must be a non-nil pointer")
	}
	v = v.Elem()
	t := v.Type()
	var missingFields []string
	c.checkStruct(t, v, "", &missingFields)
	if len(missingFields) > 0 {
		return fmt.Errorf("missing required configuration fields: %v", missingFields)
	}
	return nil
}

func (c *LoaderImpl) checkStruct(t reflect.Type, v reflect.Value, parent string, missingFields *[]string) {
	for i := range t.NumField() {
		field := t.Field(i)
		fieldValue := v.Field(i)
		if !fieldValue.CanInterface() {
			continue
		}
		fullName := c.getFieldFullName(field, parent)
		if field.Type.Kind() == reflect.Struct {
			c.checkStruct(field.Type, fieldValue, fullName, missingFields)
			continue
		}
		if field.Type.Kind() == reflect.Pointer {
			if fieldValue.IsNil() {
				*missingFields = append(*missingFields, fullName)
				continue
			}
			fieldValue = fieldValue.Elem()
		}
		c.checkFieldValue(field, fieldValue, fullName, missingFields)
	}
}

func (c *LoaderImpl) getFieldFullName(field reflect.StructField, parent string) string {
	yamlTag := field.Tag.Get("yaml")
	if yamlTag == "" {
		yamlTag = field.Name
	}
	fullName := yamlTag
	if parent != "" {
		fullName = parent + "." + yamlTag
	}
	return fullName
}

func (c *LoaderImpl) checkFieldValue(
	field reflect.StructField,
	fieldValue reflect.Value,
	fullName string,
	missingFields *[]string,
) {
	optional := field.Tag.Get("optional") == "true"
	if !optional && c.isZeroValue(fieldValue) {
		*missingFields = append(*missingFields, fullName)
	}
}

func (c *LoaderImpl) isZeroValue(fieldValue reflect.Value) bool {
	switch fieldValue.Kind() {
	case reflect.String:
		return fieldValue.String() == ""
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fieldValue.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return fieldValue.Uint() == 0
	case reflect.Bool:
		return !fieldValue.Bool()
	case reflect.Float32, reflect.Float64:
		return fieldValue.Float() == 0
	default:
		return false
	}
}

func (c *LoaderImpl) Clean() {
	c.nanostackConfig = nil
	c.configRegistry = make(map[string]any)
}
