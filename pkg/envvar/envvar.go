package envvar

import (
	"errors"
	"strings"
	"time"

	"github.com/kelseyhightower/envconfig"
)

var envVars EnvironmentalVariables

type EnvironmentalVariables struct {
	AltinnPlatformBaseURL string        `split_words:"true" required:"true"`
	AltinnOrgNumber       string        `split_words:"true" required:"true"`
	AltinnOrgCode         string        `split_words:"true" required:"true"`
	AltinnTimeout         time.Duration `split_words:"true" default:"30s"`
}

func Load() error {
	var loaded EnvironmentalVariables
	if err := envconfig.Process("altinnator", &loaded); err != nil {
		return err
	}
	for _, required := range []struct{ name, value string }{
		{"ALTINNATOR_ALTINN_PLATFORM_BASE_URL", loaded.AltinnPlatformBaseURL},
		{"ALTINNATOR_ALTINN_ORG_NUMBER", loaded.AltinnOrgNumber},
		{"ALTINNATOR_ALTINN_ORG_CODE", loaded.AltinnOrgCode},
	} {
		if strings.TrimSpace(required.value) == "" {
			return errors.New(required.name + " must not be blank")
		}
	}
	// An http.Client with no timeout waits forever
	if loaded.AltinnTimeout <= 0 {
		return errors.New("ALTINNATOR_ALTINN_TIMEOUT must be positive")
	}
	envVars = loaded
	return nil
}

func Get() EnvironmentalVariables {
	return envVars
}
