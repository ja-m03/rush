FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY db db
COPY internal internal
COPY contracts contracts
ARG REVISION=container-unversioned
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-X rush/internal/build.Revision=${REVISION}" -o /out/ ./cmd/...

FROM scratch
COPY --from=build /out/ /
# The page is part of the image. A build replaces its folder, and a container that
# had the old one mounted would be left with nothing.
COPY web/out /web
USER 65532:65532
