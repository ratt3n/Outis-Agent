package main

import (
	"context"
	"log"
	"os"

	"github.com/ratt3n/Outis-Agent/src/entrypoint"
)

// main 启动 canonical ./src Web 入口，并把启动或关闭错误交给进程日志。
func main() {
	if err := entrypoint.Run(context.Background(), os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
