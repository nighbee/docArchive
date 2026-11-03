# One image for every run mode: the command picks api | worker-ocr | worker-llm | scheduler | migrate.
# Build from the repo root: docker build -f deploy/docker/Dockerfile .

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/docarchive ./cmd/docarchive \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/devmock ./cmd/devmock

FROM gcr.io/distroless/static-debian12:nonroot AS runtime
COPY --from=build /out/docarchive /usr/local/bin/docarchive
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/docarchive"]
CMD ["api"]

# Dev-only stand-in for the LLM and OCR engines.
FROM gcr.io/distroless/static-debian12:nonroot AS devmock
COPY --from=build /out/devmock /usr/local/bin/devmock
USER nonroot:nonroot
EXPOSE 8090
ENTRYPOINT ["/usr/local/bin/devmock"]
