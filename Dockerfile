# SPDX-License-Identifier: AGPL-3.0-only

# The binary is built outside, by GoReleaser or CI, at <os>/<arch>/wickframe in
# the build context (13-deployment §3).
ARG BASE=gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
FROM ${BASE} AS home

FROM ${BASE}
ARG TARGETPLATFORM
LABEL org.opencontainers.image.title="Wickframe" \
      org.opencontainers.image.description="Self-hosted charting and alerts with market data you connect yourself" \
      org.opencontainers.image.source="https://github.com/amanuelmr/wickframe" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
COPY ${TARGETPLATFORM}/wickframe /wickframe
# distroless has no shell to mkdir with, and a volume directory the image does
# not create is owned by root: copy the base's empty home, owned by nonroot.
COPY --from=home --chown=65532:65532 /home/nonroot /data
# Server mode, which requires sign-in, listens off loopback, as a published
# port needs; it also requires a secret key, which the operator supplies
# (11-security T1 and §5).
ENV WICKFRAME_MODE=server WICKFRAME_DATA_DIR=/data WICKFRAME_SERVER_LISTEN=0.0.0.0:7317
VOLUME /data
EXPOSE 7317
HEALTHCHECK --interval=30s --timeout=5s CMD ["/wickframe", "healthcheck"]
ENTRYPOINT ["/wickframe"]
CMD ["serve"]
