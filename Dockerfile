# --- build -------------------------------------------------------------------
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.* VERSION ./
RUN go mod download
COPY *.go CHANGELOG.md ./
COPY internal ./internal
COPY templates ./templates
COPY assets ./assets
ARG BUILD=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.build=${BUILD}" -o /ano . && mkdir -p /out/data

# --- runtime -----------------------------------------------------------------
# distroless static: no shell, ca-certs and a nonroot user.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /ano /ano
# /data owned by the app's user: a new Docker volume mounted there takes this owner, so the
# reports file can be written (Kubernetes: fsGroup 65532 does the same).
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
EXPOSE 8080
# -healthcheck follows ANO_LISTEN, so changing the port keeps the check right.
HEALTHCHECK --interval=30s --timeout=3s --retries=3 CMD ["/ano", "-healthcheck"]
ENTRYPOINT ["/ano"]
