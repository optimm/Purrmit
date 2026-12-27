FROM scratch
COPY agent-security /agent-security
USER 65532:65532
ENTRYPOINT ["/agent-security"]
