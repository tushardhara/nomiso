# The M0 stub image (docs/HOSTING.md). Build context: /opt/nomiso/build on the
# server, holding only this file and the nomiso-m0-stub binary cross-compiled
# on a Mac (deploy/vps/README.md, step 2). Nothing else goes in the image.
# The stub needs no CA certificates: it never calls out.
FROM alpine:3.23@sha256:85fe1e81d6758c208f3e1eed4338a1997e19d4be002d4dd32d3100c9a8c010a0
COPY --chmod=0555 nomiso-m0-stub /usr/local/bin/nomiso-m0-stub
# A UID no other container, user or file on the host uses (step 0 checks),
# kept outside the 10001+ range other apps on a host tend to count up from.
USER 10100:10100
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/nomiso-m0-stub"]
