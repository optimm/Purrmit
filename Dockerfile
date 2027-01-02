# The release workflow supplies the native Linux CLI under release/linux.
FROM gcr.io/distroless/cc-debian13:nonroot@sha256:147226966a55b5d45e282d5c504872f2b0abcc2ef2a3a7eba44f8e175f872bdd
ARG TARGETARCH
LABEL org.opencontainers.image.source="https://github.com/optimm/Purrmit"
COPY --chmod=0755 release/linux/${TARGETARCH}/purrmit /usr/local/bin/purrmit
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/purrmit"]
