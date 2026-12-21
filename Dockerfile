FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /mayfly .

# A platform sandbox runs its command with sh, so the image needs a shell.
FROM alpine:3
RUN apk add --no-cache ca-certificates
COPY --from=build /mayfly /usr/local/bin/mayfly
USER 65532:65532
CMD ["mayfly"]
