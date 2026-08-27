package tools

import (
	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

// init 注册本包写入 Eino checkpoint 的具体中断类型，确保 401/403 可以暂停恢复而不会在 Gob 编码时失败。
func init() {
	schema.Register[httpInterruptState]()
	schema.Register[browserLoginState]()
	schema.Register[domain.AuthRequest]()
}
