#!/usr/bin/env python3
"""A small HTTP proxy with an allow list and a log, for experiments only.

    allow-proxy.py PORT LOGFILE HOST [HOST...]

A HOST allows that name and its subdomains. CONNECT (HTTPS, ssh) and plain
HTTP requests are judged by the host they name; the proxy never decrypts.
Each decision is one line of LOGFILE: "allow HOST:PORT" or "block HOST:PORT".
It stands in for the filtering proxy ateam would run for a VM.
"""
import socket
import sys
import threading

PORT, LOG, ALLOWED = int(sys.argv[1]), sys.argv[2], [h.lower() for h in sys.argv[3:]]
lock = threading.Lock()


def allowed(host):
    host = host.lower().rstrip(".")
    return any(host == a or host.endswith("." + a) for a in ALLOWED)


def log(verdict, host, port):
    with lock, open(LOG, "a") as f:
        f.write(f"{verdict} {host}:{port}\n")


def pipe(a, b):
    try:
        while data := a.recv(65536):
            b.sendall(data)
    except OSError:
        pass
    finally:
        for s in (a, b):
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass


def handle(client):
    try:
        head = b""
        while b"\r\n\r\n" not in head and len(head) < 65536:
            chunk = client.recv(4096)
            if not chunk:
                return
            head += chunk
        method, target, _ = head.split(b"\r\n", 1)[0].decode("latin-1").split(" ", 2)
        if method == "CONNECT":
            host, _, port = target.rpartition(":")
            port = int(port)
        else:
            rest = target.split("://", 1)[1] if "://" in target else target
            hostport = rest.split("/", 1)[0]
            host, _, port = hostport.partition(":")
            port = int(port or 80)
        if not allowed(host):
            log("block", host, port)
            client.sendall(b"HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
            return
        log("allow", host, port)
        upstream = socket.create_connection((host, port), timeout=20)
        upstream.settimeout(None)
        if method == "CONNECT":
            client.sendall(b"HTTP/1.1 200 Connection established\r\n\r\n")
        else:
            upstream.sendall(head)
        threading.Thread(target=pipe, args=(upstream, client), daemon=True).start()
        pipe(client, upstream)
    except Exception:
        pass
    finally:
        client.close()


server = socket.socket()
server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
server.bind(("127.0.0.1", PORT))
server.listen(128)
while True:
    conn, _ = server.accept()
    threading.Thread(target=handle, args=(conn,), daemon=True).start()
