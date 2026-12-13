// Command chatbot is a small Laravel Go application: a chat with an agent that
// uses tools, and pages that show the traces and costs of its answers. Run it
// from the SDK's folder with make chat.
package main

import (
	laravel "go.laravel.com"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/bootstrap"
)

func main() {
	laravel.Run(bootstrap.Options())
}
