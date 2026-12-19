package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/amirzre/loom/internal/config"
)

// TestConfigurationReferenceMatchesSchemaAndLoadedDefaults keeps the public
// site/reference/configuration.md table aligned with the Config struct and its
// loaded defaults.
func TestConfigurationReferenceMatchesSchemaAndLoadedDefaults(t *testing.T) {
	raw, err := os.ReadFile(
		filepath.Join("..", "..", "site", "reference", "configuration.md"),
	)
	if err != nil {
		t.Fatal(err)
	}

	rows := map[string]string{}
	pattern := regexp.MustCompile("(?m)^\\| `([^`]+)` \\| `([^`]+)` \\|")
	for _, match := range pattern.FindAllStringSubmatch(string(raw), -1) {
		if _, ok := rows[match[1]]; ok {
			t.Fatalf("duplicate reference field %s", match[1])
		}
		rows[match[1]] = match[2]
	}

	path := filepath.Join(t.TempDir(), "minimal.yaml")
	content := "listen: 127.0.0.1:15432\n" +
		"backend: {dsn: 'postgres://example@localhost/example?sslmode=disable'}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	durationType := reflect.TypeFor[config.Duration]()
	seen := map[string]bool{}

	var walk func(reflect.Value, string)
	walk = func(value reflect.Value, prefix string) {
		typ := value.Type()
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			tag := strings.Split(field.Tag.Get("yaml"), ",")[0]
			if tag == "-" || tag == "" {
				continue
			}

			name := prefix + tag
			fieldValue := value.Field(i)
			if fieldValue.Kind() == reflect.Struct && fieldValue.Type() != durationType {
				walk(fieldValue, name+".")
				continue
			}

			seen[name] = true
			documented, exists := rows[name]
			if !exists {
				t.Errorf("missing configuration reference: %s", name)
				continue
			}

			if fieldValue.Kind() == reflect.Slice &&
				fieldValue.Type().Elem().Kind() == reflect.Struct {
				walk(reflect.Zero(fieldValue.Type().Elem()), name+"[].")
			}

			if strings.Contains(name, "[]") || name == "listen" || name == "backend.dsn" {
				continue
			}

			want := ""
			switch {
			case fieldValue.Type() == durationType:
				want = fieldValue.Interface().(config.Duration).String()
			case fieldValue.Kind() == reflect.String:
				want = fieldValue.String()
				if want == "" {
					want = `""`
				}
			case fieldValue.Kind() == reflect.Bool:
				if fieldValue.Bool() {
					want = "true"
				} else {
					want = "false"
				}
			case fieldValue.Kind() == reflect.Slice:
				want = "[]"
			default:
				want = strings.TrimSpace(fmt.Sprint(fieldValue.Interface()))
			}

			if documented != want {
				t.Errorf("%s documented loaded default %q, actual %q", name, documented, want)
			}
		}
	}

	walk(reflect.ValueOf(*cfg), "")

	for name := range rows {
		if !seen[name] {
			t.Errorf("reference has unknown configuration field: %s", name)
		}
	}
}
