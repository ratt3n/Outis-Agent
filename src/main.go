package main

import (
	"context"
	"log"
	"os"

	"github.com/ratt3n/Outis-Agent/src/entrypoint"
	"github.com/ratt3n/Outis-Agent/src/settings"
)

// main 启动 canonical ./src Web 入口，并把启动或关闭错误交给进程日志。
func main() {
	if err := entrypoint.Run(context.Background(), os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

// modelSettingsOptions 保留旧测试入口，将默认模型设置委托给共享 entrypoint 包。
func modelSettingsOptions(apiKeyEnv, baseURL, modelName string) settings.Options {
	return entrypoint.ModelSettingsOptions(apiKeyEnv, baseURL, modelName)
}

// validateListenAddress 保留旧测试入口，复用共享的回环地址校验。
func validateListenAddress(address string) error {
	return entrypoint.ValidateListenAddress(address)
}
