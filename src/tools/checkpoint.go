package tools

import (
	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

// Stateful tool interrupts are stored behind interface fields in Eino's
// checkpoint. Register every concrete value that this package places there so
// a 401/403 can pause and resume instead of failing during Gob encoding.
func init() {
	schema.Register[httpInterruptState]()
	schema.Register[browserLoginState]()
	schema.Register[domain.AuthRequest]()
}
