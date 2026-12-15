# Enebula Charge API image. Build from the repository root:
#   docker build -f backend/Dockerfile -t enebula-charge-api backend
# Contains the API and the migration tool only (not the seed, which creates
# simulated chargers, and not the simulators).
FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/api ./cmd/api \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/migrate ./cmd/migrate

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/api /out/migrate /app/
USER nonroot:nonroot
EXPOSE 8000 9000
ENTRYPOINT ["/app/api"]
