FROM docker.io/library/debian:trixie-slim AS novnc
# Extract the browser client without installing the server-side novnc tools.
WORKDIR /tmp
RUN apt-get update && apt-get download novnc && \
    dpkg-deb -x novnc_*.deb /client && \
    cd /client/usr/share/novnc && mkdir /static && \
    cp -R app core vendor vnc.html defaults.json mandatory.json /static/

FROM docker.io/library/debian:trixie-slim
RUN apt-get update && apt-get upgrade -y && \
    apt-get install -y --no-install-recommends \
        ca-certificates chromium xvfb x11-utils x11vnc websockify curl bash git xdg-utils util-linux procps && \
    rm -rf /var/lib/apt/lists/*
COPY --from=novnc /static/ /usr/share/novnc/
COPY --from=novnc /client/usr/share/novnc/package.json /usr/share/novnc/package.json
COPY --from=novnc /client/usr/share/doc/novnc/copyright /usr/share/doc/novnc/copyright
COPY --chmod=0755 relay-worker /usr/local/bin/relay-worker
COPY --chmod=0755 deploy/worker/start.sh deploy/worker/launch.sh deploy/worker/xdg-open /usr/local/bin/
ENV HOME=/home/relay DISPLAY=:99 HTTPS_PROXY=http://127.0.0.1:3128 HTTP_PROXY=http://127.0.0.1:3128 NO_PROXY=127.0.0.1,localhost
WORKDIR /workspace
ENTRYPOINT ["/usr/local/bin/start.sh"]
