# Build is done by goreleaser or `make linux`; this image only carries the binary.
FROM gcr.io/distroless/static-debian12:nonroot
ARG TARGETARCH
COPY dist/machinator-linux-${TARGETARCH} /usr/local/bin/machinator
USER nonroot
ENTRYPOINT ["/usr/local/bin/machinator"]
CMD ["hub"]
