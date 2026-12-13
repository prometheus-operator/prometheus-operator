// Copyright The prometheus-operator Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package validation

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"text/template"

	"github.com/prometheus/alertmanager/config/common"
	"k8s.io/utils/ptr"
)

// FieldError associates a JSON field path with a validation error while
// preserving the wrapped error message.
type FieldError struct {
	Field string
	Err   error
}

// Error returns the wrapped validation error message.
func (e *FieldError) Error() string {
	return e.Err.Error()
}

// Unwrap returns the wrapped error.
func (e *FieldError) Unwrap() error {
	return e.Err
}

// WrapWithField attaches or prepends a JSON field path segment to err.
// It returns nil if err is nil.
func WrapWithField(prefix string, err error) error {
	if err == nil || prefix == "" {
		return err
	}

	var fieldErr *FieldError
	if errors.As(err, &fieldErr) && fieldErr.Field != "" {
		return &FieldError{
			Field: prefix + "." + fieldErr.Field,
			Err:   err,
		}
	}

	return &FieldError{
		Field: prefix,
		Err:   err,
	}
}

// ValidateConfigSlice validates each configuration item in configs and wraps
// any error with the zero-indexed JSON array path and item context.
func ValidateConfigSlice[T any](field string, configs []T, validate func(T) error) error {
	for i, conf := range configs {
		if err := validate(conf); err != nil {
			return WrapWithField(
				fmt.Sprintf("%s[%d]", field, i),
				fmt.Errorf("'%s'[%d]: %w", field, i, err),
			)
		}
	}

	return nil
}

// ValidateHTTPConfig validates an HTTPConfig block via validateFn and annotates
// any error with the "httpConfig" field path.
func ValidateHTTPConfig(validateFn func() error) error {
	if err := validateFn(); err != nil {
		return WrapWithField("httpConfig", fmt.Errorf("'httpConfig': %w", err))
	}

	return nil
}

// ValidateURLFieldPtr validates url as a plain URL pointer and annotates any
// error with field.
func ValidateURLFieldPtr(field string, url *string) error {
	if err := ValidateURLPtr(url); err != nil {
		return WrapWithField(field, fmt.Errorf("invalid '%s': %w", field, err))
	}

	return nil
}

// ValidateTemplateURLFieldPtr validates url as a template or secret URL pointer
// and annotates any error with field.
func ValidateTemplateURLFieldPtr(field string, url *string) error {
	if err := ValidateTemplateURLPtr(url); err != nil {
		return WrapWithField(field, fmt.Errorf("invalid '%s': %w", field, err))
	}

	return nil
}

// ValidateTemplateURLField validates url as a template or secret URL string and
// annotates any error with field.
func ValidateTemplateURLField(field, url string) error {
	if err := ValidateTemplateURL(url); err != nil {
		return WrapWithField(field, fmt.Errorf("invalid '%s': %w", field, err))
	}

	return nil
}

// NotEmpty is a validator that returns an error if the provided value is empty.
func NotEmpty(value string) error {
	if value == "" {
		return errors.New("value cannot be empty")
	}

	return nil
}

// ValidateURLPtr validates a URL string pointer.
// If the pointer is nil, it will return no error.
func ValidateURLPtr(url *string) error {
	return validateStringPtr(url, func(url string) error {
		if _, err := ValidateURL(url); err != nil {
			return err
		}
		return nil
	})
}

// ValidateURL against the config.URL
// This could potentially become a regex and be validated via OpenAPI
// but right now, since we know we need to unmarshal into an upstream type
// after conversion, we validate we don't error when doing so.
func ValidateURL(url string) (*common.URL, error) {
	var u common.URL
	err := json.Unmarshal(fmt.Appendf(nil, `"%s"`, url), &u)
	if err != nil {
		return nil, fmt.Errorf("validate url from string failed for %s: %w", url, err)
	}

	return &u, nil
}

// ValidateTemplateURLPtr validates a URL string pointer which can be a Go
// template.
// If the pointer is nil, it will return no error.
func ValidateTemplateURLPtr(url *string) error {
	return validateStringPtr(url, ValidateTemplateURL)
}

// ValidateTemplateURL validates a URL string against the config.URL.
// If the value is a Go template then the function ensures that the template
// definition is valid.
func ValidateTemplateURL(url string) error {
	if strings.Contains(url, "{{") {
		_, err := template.New("").Parse(url)
		if err != nil {
			return err
		}
		return nil
	}

	// Assume that the URL is a secret for safety.
	return ValidateSecretURL(url)
}

func validateStringPtr(s *string, validFn func(string) error) error {
	if ptr.Deref(s, "") == "" {
		return nil
	}

	return validFn(*s)
}

// ValidateSecretURL against config.URL
// This is for URLs which are retrieved from secrets and should not
// logged as part of the err.
func ValidateSecretURL(url string) error {
	var u common.SecretURL

	err := u.UnmarshalJSON(fmt.Appendf(nil, `"%s"`, url))
	if err != nil {
		return fmt.Errorf("validate url from string failed with error: %w", err)
	}

	return nil
}
