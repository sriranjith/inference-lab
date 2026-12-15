package benchmark

// GatewayProxyPort is the localhost port of the GuideLLM gateway proxy.
const GatewayProxyPort = 18080

// GatewayProxyScript runs inside a GuideLLM container. The benchmark process
// sees only localhost; its gateway credential stays in this short-lived proxy
// and is removed from the GuideLLM subprocess environment.
const GatewayProxyScript = `import http.client, http.server, os, subprocess, sys, threading
key = os.environ.pop("GUIDE_GATEWAY_KEY")
host = os.environ.pop("GUIDE_GATEWAY_HOST")
class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.0"
    def log_message(self, *args): pass
    def forward(self):
        conn = http.client.HTTPConnection(host, timeout=180)
        size = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(size) if size else None
        headers = {k:v for k,v in self.headers.items() if k.lower() not in ("authorization", "host", "connection", "transfer-encoding")}
        headers["Authorization"] = "Bearer " + key
        try:
            path = "/healthz" if self.path == "/health" else self.path
            conn.request(self.command, path, body=body, headers=headers)
            response = conn.getresponse()
            self.send_response(response.status)
            for name, value in response.getheaders():
                if name.lower() not in ("transfer-encoding", "connection", "content-length"):
                    self.send_header(name, value)
            self.end_headers()
            while True:
                chunk = response.read1(4096)
                if not chunk: break
                self.wfile.write(chunk)
                self.wfile.flush()
        except (OSError, http.client.HTTPException): pass
        finally: conn.close()
    do_GET = forward
    do_POST = forward
server = http.server.ThreadingHTTPServer(("127.0.0.1", 18080), Handler)
threading.Thread(target=server.serve_forever, daemon=True).start()
try: sys.exit(subprocess.call(["guidellm"] + sys.argv[1:], env=os.environ.copy()))
finally: server.shutdown()
`
