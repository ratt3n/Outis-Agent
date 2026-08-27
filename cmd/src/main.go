// Command src 是 canonical ./src 的兼容别名；两个命令启动同一个本地 Web 控制面。
package main

import (
	"context"
	"log"
	"os"

	"github.com/ratt3n/Outis-Agent/src/entrypoint"
)

// main 调用共享入口启动兼容命令，确保参数和资源清理行为与 ./src 一致。
func main() {
	if err := entrypoint.Run(context.Background(), os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
