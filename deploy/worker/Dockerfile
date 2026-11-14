FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates chromium xvfb x11vnc novnc websockify curl bash git xdg-utils util-linux && rm -rf /var/lib/apt/lists/*
COPY --chmod=0755 relay-worker /usr/local/bin/relay-worker
COPY --chmod=0755 deploy/worker/start.sh deploy/worker/launch.sh deploy/worker/xdg-open /usr/local/bin/
ENV HOME=/home/relay DISPLAY=:99 HTTPS_PROXY=http://127.0.0.1:3128 HTTP_PROXY=http://127.0.0.1:3128 NO_PROXY=127.0.0.1,localhost
WORKDIR /workspace
ENTRYPOINT ["/usr/local/bin/start.sh"]
