# Multi-stage static build: builder compiles the ops binary with the Go toolchain,
# runtime ships only the static binary as a non-root user.
FROM golang:1.27 AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/ops ./cmd/ops

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/ops /ops
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/ops"]
