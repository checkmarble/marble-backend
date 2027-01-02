package pubapi

import (
	"embed"
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"gopkg.in/yaml.v3"
)

//go:embed openapi/*
var OPENAPI_SOURCES embed.FS

type Config struct {
	DefaultTimeout    time.Duration
	DecisionTimeout   time.Duration
	TenantOIDCEnabled bool
}

func InitPublicApi() {
	if validator, ok := binding.Validator.Engine().(*validator.Validate); ok {
		validator.RegisterTagNameFunc(utils.FieldNameFromTag)
	}
}

func GetOpenApiForVersion(version string) (*openapi3.T, error) {
	var yamlSpec map[string]any

	b, err := OPENAPI_SOURCES.ReadFile("openapi/" + version + ".yml")
	if err != nil {
		return nil, errors.Wrapf(models.NotFoundError,
			"could not find OpenAPI spec for version '%s'", version)
	}

	if err := yaml.Unmarshal(b, &yamlSpec); err != nil {
		return nil, errors.Wrap(err, "could not parse OpenAPI YAML file")
	}

	jsonSpec, err := json.Marshal(yamlSpec)
	if err != nil {
		return nil, errors.Wrap(err, "could not convert OpenAPI YAML to JSON")
	}

	spec, err := openapi3.NewLoader().LoadFromData(jsonSpec)
	if err != nil {
		return nil, err
	}

	return spec, nil
}
