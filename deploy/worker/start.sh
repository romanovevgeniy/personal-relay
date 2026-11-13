#!/bin/bash
set -eu
mkdir -p "$HOME/.cache" "$HOME/.config"
Xvfb :99 -screen 0 1280x800x24 -nolisten tcp >/dev/null 2>&1 &
xvfb=$!
for n in $(seq 1 100); do
  xdpyinfo -display :99 >/dev/null 2>&1 && break
  kill -0 "$xvfb" 2>/dev/null || exit 1
  sleep 0.1
done
xdpyinfo -display :99 >/dev/null 2>&1 || exit 1
x11vnc -display :99 -localhost -nopw -forever -shared -quiet >/dev/null 2>&1 &
vnc=$!
for n in $(seq 1 100); do
  (echo >/dev/tcp/127.0.0.1/5900) >/dev/null 2>&1 && break
  kill -0 "$vnc" 2>/dev/null || exit 1
  sleep 0.1
done
(echo >/dev/tcp/127.0.0.1/5900) >/dev/null 2>&1 || exit 1
websockify --web=/usr/share/novnc 127.0.0.1:6080 127.0.0.1:5900 >/dev/null 2>&1 &
web=$!
for n in $(seq 1 100); do
  curl -fsS --max-time 1 --noproxy '*' http://127.0.0.1:6080/vnc.html >/dev/null 2>&1 && break
  kill -0 "$web" 2>/dev/null || exit 1
  sleep 0.1
done
curl -fsS --max-time 1 --noproxy '*' http://127.0.0.1:6080/vnc.html >/dev/null 2>&1 || exit 1
wait -n "$xvfb" "$vnc" "$web"
exit 1
