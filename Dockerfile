FROM golang:1.27.4 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /notcinema-bot .
# Distroless has no /data and no shell to make one. Docker seeds a new named
# volume from the image's mount point, owner included, so the image must
# carry /data owned by the nonroot user or the bot can write nothing there.
RUN mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
# GHCR links the package to this repo by the source label; without it the
# first push from Actions is refused.
LABEL org.opencontainers.image.source="https://github.com/cavnfox-lab/notcinema-bot" \
      org.opencontainers.image.description="NotCinema Discord bot" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /notcinema-bot /notcinema-bot
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532
VOLUME /data
ENTRYPOINT ["/notcinema-bot"]
