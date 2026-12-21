FROM docker.io/library/busybox@sha256:850f8d5ddea5167d5818f023fbbf809d9dcffc9d3c844e597e26b27b401ab7d5
COPY workload /usr/local/bin/kml-oom-load
USER 65532:65532
CMD ["sleep", "3600"]
