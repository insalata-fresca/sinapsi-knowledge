FROM docker.io/library/golang:1.25.14-bookworm@sha256:3b4a11519ad929d1e1d261a12cff056f0c85b735253d7d861346b9c6f8b36437 AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

FROM source AS test
RUN go vet ./... && go test ./...

FROM source AS build
RUN CGO_ENABLED=0 go build -trimpath -o /out/sinapsi-knowledge ./cmd/sinapsi-knowledge

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/sinapsi-knowledge /sinapsi-knowledge
ENV LISTEN_ADDR=:8080 KNOWLEDGE_ROOT=/knowledge
EXPOSE 8080
USER 65532:65532
HEALTHCHECK CMD ["/sinapsi-knowledge", "healthcheck"]
ENTRYPOINT ["/sinapsi-knowledge"]
