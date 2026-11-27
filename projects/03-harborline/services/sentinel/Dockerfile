# Build a small static binary, then ship it in a minimal image with no shell.
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/sentinel ./cmd/sentinel

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/sentinel /sentinel
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/sentinel"]
