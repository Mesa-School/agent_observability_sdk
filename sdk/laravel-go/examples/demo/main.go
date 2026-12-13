// Command demo is a small Laravel Go application with a traced support agent.
// Run it from the SDK's folder with make demo.
package main

import (
	laravel "go.laravel.com"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/demo/bootstrap"
)

func main() {
	laravel.Run(bootstrap.Options())
}
