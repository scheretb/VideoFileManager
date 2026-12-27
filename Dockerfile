FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
RUN go vet ./... && go test ./... && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /video-file-manager .

FROM alpine:3.22
COPY --from=build /video-file-manager /usr/local/bin/
ENV PUID=99 PGID=100
EXPOSE 8080
VOLUME /config
HEALTHCHECK --interval=60s --timeout=6s --start-period=10s CMD ["video-file-manager", "-health"]
CMD ["video-file-manager"]
