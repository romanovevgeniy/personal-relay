"""Local-only fixture for Caddy streaming/cancellation regression checks."""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def do_GET(self):
        if self.path in ("/sse", "/pending"):
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream" if self.path == "/sse" else "application/json")
            if self.path == "/pending":
                self.send_header("Content-Length", "100")
            self.end_headers()
            self.wfile.write(b"event: ping\ndata: {}\n\n")
            self.wfile.flush()
            self.connection.settimeout(5)
            try:
                if self.connection.recv(1) == b"":
                    Path("/tmp/canceled" if self.path == "/sse" else "/tmp/pending-canceled").touch()
            except TimeoutError:
                pass
            self.close_connection = True
        else:
            self.send_response(200)
            self.send_header("Content-Length", "2")
            self.end_headers()
            self.wfile.write(b"ok")


ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
