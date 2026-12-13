# Documentation

| Document | What it covers |
|---|---|
| [usage-guide.md](usage-guide.md) | **Start here.** Set up, test, run the chatbot, watch traces arrive live, use PostgreSQL, fix common errors |
| [architecture.md](architecture.md) | How the SDK works: components, the request path, data model, failure handling, stage 1 → 2 |
| [../sdk/python/README.md](../sdk/python/README.md) | Using the SDK: install, tracing, privacy, cost, stores, operating it, tests |
| [../sdk/laravel-go/README.md](../sdk/laravel-go/README.md) | The SDK for Laravel Go (MongoDB only): try the demo from PowerShell, see the traces in MongoDB, set it up, with diagrams of how it works |
| [../examples/chatbot/README.md](../examples/chatbot/README.md) | The demo chatbot: OpenRouter agent traced into MongoDB, with a trace viewer |
| [../infra/stage1/README.md](../infra/stage1/README.md) | PostgreSQL + Grafana with Docker Compose |
| [research/design-report.md](research/design-report.md) | The research report behind the design: how existing tracing SDKs work, with sources |
| [research/notes/](research/notes) | Research notes: [SDK architectures](research/notes/existing-sdk-architecture.md), [non-blocking export](research/notes/non-blocking-export.md), [capture and cost](research/notes/capture-and-cost.md), [pluggable storage](research/notes/pluggable-storage.md) |
| [research/laravel-go/port-report.md](research/laravel-go/port-report.md) | Research from before the Laravel Go SDK was built. Notes: [framework and packages](research/laravel-go/notes/framework-and-packages.md), [data, queues and deployment](research/laravel-go/notes/data-queues-and-deploy.md), [LLM clients](research/laravel-go/notes/llm-clients.md), [tracing libraries](research/laravel-go/notes/tracing-libraries.md) |
| [plan/index.html](plan/index.html) | The visual build plan with diagrams. Download it and open it in a browser; GitHub shows only its HTML source. |
| [images/](images) | Screenshots of the demo chatbot and of a Laravel Go trace |
