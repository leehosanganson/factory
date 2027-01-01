# syntax=docker/dockerfile:1
# The fake GitHub for the end-to-end suite. It is never part of the product image.
FROM golang:1.26.12-alpine AS build
WORKDIR /src
COPY main.go ./
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go build -trimpath -o /out/fake-github main.go

FROM alpine:3.25
# git http-backend serves the seeded repository; Alpine ships it in the git-daemon package.
RUN apk add --no-cache git git-daemon && addgroup -S -g 65532 fake && adduser -S -D -H -u 65532 -G fake fake \
    && mkdir -p /srv/fake-github && chown 65532:65532 /srv/fake-github
COPY --from=build /out/fake-github /fake-github
ENV FAKE_GITHUB_DATA=/srv/fake-github HOME=/tmp
USER 65532:65532
ENTRYPOINT ["/fake-github"]
