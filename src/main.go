package main

import (
	"context"
	"log"
	"os"

	"github.com/ratt3n/Outis-Agent/src/entrypoint"
	"github.com/ratt3n/Outis-Agent/src/settings"
)

func main() {
	if err := entrypoint.Run(context.Background(), os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func modelSettingsOptions(apiKeyEnv, baseURL, modelName string) settings.Options {
	return entrypoint.ModelSettingsOptions(apiKeyEnv, baseURL, modelName)
}

func validateListenAddress(address string) error {
	return entrypoint.ValidateListenAddress(address)
}
