// Command src is kept as a compatibility alias for the canonical ./src
// entrypoint. Both commands start the same local Web control plane.
package main

import (
	"context"
	"log"
	"os"

	"github.com/ratt3n/Outis-Agent/src/entrypoint"
)

func main() {
	if err := entrypoint.Run(context.Background(), os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
