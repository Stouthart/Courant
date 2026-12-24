# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# The Go stage runs on the builder's own platform and cross-compiles, so no emulation is needed for any of the images.
# Each image by its digest as well as its tag: a tag can be moved to other contents, a digest can't.
FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH TARGETVARIANT
# GOARM is the 7 of linux/arm/v7, and empty for the others. -trimpath and -ldflags as the documented build; the
# default.pgo next to main.go is picked up by go build by itself.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags='-s -w' -o /out/courant . \
 && mkdir /out/data

# Nothing but the program, the certificates it needs for HTTPS feeds, and an empty data folder for the user it runs
# as, and for that user alone: COPY makes the folder anew, so --chmod gives its mode. The time zones are in the program.
FROM scratch
ARG VERSION=dev
ARG REVISION=
ARG CREATED=
LABEL org.opencontainers.image.title="Courant" \
      org.opencontainers.image.description="A small self-hosted feed reader: one binary, RSS, Atom and JSON feeds in SQLite, served as an installable web app" \
      org.opencontainers.image.source="https://github.com/Stouthart/Courant" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.revision="$REVISION" \
      org.opencontainers.image.created="$CREATED"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build --chown=65532:65532 --chmod=700 /out/data /data
COPY --from=build /out/courant /courant
USER 65532:65532
# The program's own default, courant.db, is then /data/courant.db, and its backups, images and logo are next to it.
WORKDIR /data
VOLUME /data
EXPOSE 8843
ENTRYPOINT ["/courant"]
