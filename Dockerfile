FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

# Image finale sans shell ni gestionnaire de paquets : très peu de surface d'attaque.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /out/berthctl /out/loadtest /
EXPOSE 50051 9090
ENTRYPOINT ["/server"]
