FROM golang:1.26.2-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /rudolfs-auth ./cmd/rudolfs-auth

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /rudolfs-auth /rudolfs-auth
USER 65532:65532
ENV RUDOLFS_AUTH_LISTEN=0.0.0.0:8080
EXPOSE 8080
ENTRYPOINT ["/rudolfs-auth"]
