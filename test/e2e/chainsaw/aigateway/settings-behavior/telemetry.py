import gzip
import http.client
import json
import ssl
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


def protobuf_fields(data):
    offset = 0

    def varint():
        nonlocal offset
        value = 0
        for shift in range(0, 70, 7):
            byte = data[offset]
            offset += 1
            value |= (byte & 127) << shift
            if byte < 128:
                return value
        raise ValueError("invalid protobuf varint")

    while offset < len(data):
        number, wire_type = divmod(varint(), 8)
        if wire_type == 2:
            size = varint()
            end = offset + size
            if end > len(data):
                raise ValueError("truncated protobuf field")
            yield number, data[offset:end]
            offset = end
        elif wire_type == 0:
            varint()
        elif wire_type in (1, 5):
            offset += 8 if wire_type == 1 else 4
        else:
            raise ValueError(f"unsupported protobuf wire type: {wire_type}")


def nested(data, number):
    return (value for field, value in protobuf_fields(data) if field == number)


def access_records(data):
    # OTLP ExportLogsServiceRequest.resource_logs -> scope_logs -> log_records.
    for resource in nested(data, 1):
        for scope in nested(resource, 2):
            for record in nested(scope, 2):
                attrs = {
                    next(nested(pair, 1), b""): next(nested(pair, 2), b"")
                    for pair in nested(record, 6)
                }
                request_id = next(nested(attrs.get(b"kong.request.id", b""), 1), b"")
                request_payload = attrs.get(b"kong.gen_ai.proxy.payload.request", b"")
                response_payload = attrs.get(b"kong.gen_ai.proxy.payload.response", b"")
                if request_id:
                    yield {
                        "id": request_id.decode("ascii"),
                        "payload_present": bool(request_payload or response_payload),
                        "request_marker_present": b"settings-behavior-synthetic-prompt" in request_payload,
                    }


class Collector(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200 if self.path == "/healthz" else 404)
        self.end_headers()

    def do_POST(self):
        if self.path != "/v1/continuous-telemetry/access-logs":
            self.send_error(404)
            return
        if self.headers.get_content_type() != "application/x-protobuf":
            self.send_error(415)
            return
        try:
            data = self.rfile.read(int(self.headers["Content-Length"]))
            if self.headers.get("Content-Encoding") == "gzip":
                data = gzip.decompress(data)
            records = list(access_records(data))
        except (IndexError, KeyError, OSError, ValueError) as error:
            self.log_error("invalid OTLP request: %s", type(error).__name__)
            self.send_error(400)
            return
        for record in records:
            print(json.dumps(record), flush=True)
        self.send_response(200)
        self.end_headers()

    def log_request(self, *_args):
        pass


def serve():
    server = ThreadingHTTPServer(("", 8443), Collector)
    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain("/tls/tls.crt", "/tls/tls.key")
    server.socket = tls.wrap_socket(server.socket, server_side=True)
    server.serve_forever()


def send_request(address, case):
    model = "qwen2.5:0.5b"
    body = json.dumps({
        "model": model,
        "messages": [{"role": "user", "content": "settings-behavior-synthetic-prompt"}],
        "max_tokens": 8,
    })
    # The test-only ingress uses the data plane's self-signed certificate.
    connection = http.client.HTTPSConnection(address, timeout=30, context=ssl._create_unverified_context())
    try:
        connection.request(
            "POST", f"/settings-behavior/chat/completions?case={case}", body,
            {"Content-Type": "application/json", "X-Kong-LLM-Model": model},
        )
        response = connection.getresponse()
        if response.status != 200:
            raise RuntimeError(f"chat completion returned HTTP {response.status}")
        request_id = response.getheader("X-Kong-Request-Id")
        model_header = response.getheader("X-Kong-LLM-Model")
        result = json.load(response)
        if not request_id or not model_header or not result.get("choices"):
            raise RuntimeError(
                f"incomplete chat completion: request ID={bool(request_id)}, "
                f"model header={bool(model_header)}, choices={bool(result.get('choices'))}"
            )
        print(request_id)
    finally:
        connection.close()


if __name__ == "__main__":
    if len(sys.argv) == 1:
        serve()
    else:
        send_request(*sys.argv[1:])
