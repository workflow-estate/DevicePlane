FROM scratch
ARG TARGETARCH
COPY --chown=65532:65532 state/ /
COPY ${TARGETARCH}/deviceplane /deviceplane
USER 65532:65532
WORKDIR /data
EXPOSE 8080
ENTRYPOINT ["/deviceplane"]
CMD ["-listen-address","0.0.0.0","-state","/data/deviceplane.json"]
