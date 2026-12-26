FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
WORKDIR /src
COPY . .
ARG TARGETOS TARGETARCH VERSION
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /server .

FROM scratch
LABEL io.modelcontextprotocol.server.name="io.github.efekaya-devops/crossplane-identity-mcp"
LABEL org.opencontainers.image.source="https://github.com/efekaya-devops/crossplane-identity-mcp"
COPY --from=build /server /server
COPY LICENSE NOTICE /
USER 65532
ENTRYPOINT ["/server"]
