package provider

import "github.com/tylerlangties/pr-scout/internal/config"

func configProvider(typ, model, keyEnv string) config.Provider {
	return config.Provider{Type: typ, Model: model, APIKeyEnv: keyEnv, BaseURL: "http://localhost:1/v1"}
}
