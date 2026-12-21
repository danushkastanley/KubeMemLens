# Context: independently compiled static workload and an empty work directory.
FROM docker.io/library/busybox@sha256:850f8d5ddea5167d5818f023fbbf809d9dcffc9d3c844e597e26b27b401ab7d5
COPY workload /usr/local/bin/kml-io-workload
COPY --chown=65532:65532 work /work
USER 65532:65532
CMD ["/usr/local/bin/kml-io-workload", "idle"]
