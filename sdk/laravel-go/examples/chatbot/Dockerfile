# The chatbot, with its Dashboard and Load test pages, as one small image.
# Build it from sdk/laravel-go, which holds the SDK it uses:
#
#   docker build -f examples/chatbot/Dockerfile -t llmtrace-chatbot .
#   docker run -p 8000:8000 -e LLMTRACE_MONGO_URL=mongodb://host.docker.internal:27017 llmtrace-chatbot
#
# The same image creates the MongoDB indexes: run it with llmtrace:migrate.

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/chatbot ./examples/chatbot

# No shell and no package manager: the binary and certificates for MongoDB Atlas and the model's API.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/chatbot /chatbot
ENV APP_ENV=production SERVER_HOST=0.0.0.0 SERVER_PORT=8000
EXPOSE 8000
USER nonroot:nonroot
ENTRYPOINT ["/chatbot"]
CMD ["serve"]
