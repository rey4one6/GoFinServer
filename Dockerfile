# GoFin — one binary, built from source.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/gofin ./cmd/gofin

FROM alpine:3.21
RUN apk add --no-cache ffmpeg ca-certificates
COPY --from=build /out/gofin /usr/local/bin/gofin
VOLUME /data
EXPOSE 8096
ENTRYPOINT ["gofin"]
CMD ["-addr", ":8096", "-data", "/data/catalog.json", "-config", "/data/config.json"]
