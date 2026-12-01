#!/usr/bin/env python3
"""Сквозная проверка уже запущенного стенда Docker Compose с локальным Mailpit."""

import http.client
import json
import ssl
import subprocess
import sys
import time
import uuid
from contextlib import ExitStack, closing
from email.utils import parseaddr
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]


def compose(*args):
    return subprocess.check_output(
        ["docker", "compose", *args], cwd=ROOT, text=True, timeout=30
    )


def local_recipient():
    container = compose("ps", "-q", "mailer").strip()
    if not container:
        raise RuntimeError("Контейнер mailer не запущен. Сначала поднимите стенд Docker Compose")
    raw_env = subprocess.check_output(
        ["docker", "inspect", "--format", "{{json .Config.Env}}", container], text=True, timeout=10
    )
    env = dict(item.split("=", 1) for item in json.loads(raw_env))
    if env.get("SMTP_ADDR") != "smtp:1025":
        raise RuntimeError("Тест предназначен для Mailpit. Запустите mailer с SMTP_ADDR=smtp:1025")
    recipient = parseaddr(env.get("MAIL_TO", ""))[1]
    if not recipient:
        raise RuntimeError("В запущенном контейнере mailer отсутствует адрес MAIL_TO")
    return recipient


def published_port(service, internal_port):
    binding = compose("port", service, str(internal_port)).strip()
    return int(binding.rsplit(":", 1)[-1])


def request(port, tls, method, path, expected, data=None):
    with closing(http.client.HTTPSConnection("localhost", port, context=tls, timeout=25)) as conn:
        body = json.dumps(data).encode() if data is not None else None
        headers = {"Content-Type": "application/json"} if body is not None else {}
        conn.request(method, path, body, headers)
        response = conn.getresponse()
        payload = response.read()
        if response.status != expected:
            raise RuntimeError(f"{method} {path}: ожидался {expected}, получен {response.status}: {payload[:250]!r}")
        return payload


def reject_http(port, path):
    with closing(http.client.HTTPConnection("localhost", port, timeout=5)) as conn:
        conn.request("GET", path)
        try:
            status = conn.getresponse().status
        except (ConnectionResetError, http.client.RemoteDisconnected):
            return
        if status != 400:
            raise RuntimeError(f"HTTP на порту {port}: ожидался отказ TLS, получен HTTP {status}")


def check_internal_mtls():
    response = compose(
        "exec", "-T", "mailer-proxy", "curl", "--silent", "--show-error", "--noproxy", "*",
        "--max-time", "5", "--cacert", "/tls/ca.crt", "--write-out", "\n%{http_code}",
        "https://notes-proxy:9443/notes",
    )
    if not response.endswith("\n400") or "No required SSL certificate was sent" not in response:
        raise RuntimeError("Внутренний прокси Notes должен потребовать клиентский сертификат")


def check_app_port_is_private(peer, url):
    try:
        compose("exec", "-T", peer, "curl", "--silent", "--noproxy", "*", "--max-time", "5", url)
    except subprocess.CalledProcessError as exc:
        if exc.returncode == 7:  # DNS succeeded, but the connection was refused.
            return
        raise
    raise RuntimeError(f"Порт приложения доступен из соседнего сервиса по HTTP: {url}")


def find_message(port, tls, token):
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline:
        result = request(port, tls, "GET", "/api/v1/search?query=" + token, 200)
        messages = json.loads(result)["messages"]
        if messages:
            if len(messages) != 1 or not messages[0]["ID"]:
                raise RuntimeError("Для одной отправки ожидалось одно письмо с уникальной меткой")
            return messages[0]["ID"]
        time.sleep(0.25)
    raise RuntimeError("За 10 секунд письмо с тестовой меткой не появилось в Mailpit")


def main():
    recipient = local_recipient()
    port = published_port("mailer-proxy", 8443)
    inbox = published_port("smtp", 8025)
    ca = compose("exec", "-T", "notes-proxy", "cat", "/tls/ca.crt")
    tls = ssl.create_default_context(cadata=ca)

    request(port, tls, "GET", "/notes", 200)
    request(inbox, tls, "GET", "/api/v1/messages?limit=1", 200)
    reject_http(port, "/notes")
    reject_http(inbox, "/api/v1/messages?limit=1")
    check_internal_mtls()
    check_app_port_is_private("mailer-proxy", "http://notes-proxy:8011/notes")
    check_app_port_is_private("notes-proxy", "http://mailer-proxy:8080/healthz")
    print("HTTPS и mTLS проверены. Напрямую обратиться к HTTP-портам соседнего приложения нельзя.")

    token = uuid.uuid4().hex
    title = "Проверка доставки " + token
    content = "Текст заметки для проверки почты " + token
    with ExitStack() as cleanup:
        note = json.loads(request(port, tls, "POST", "/notes", 201, {"title": title, "content": content}))
        note_id = note["id"]
        path = "/notes/" + note_id
        cleanup.callback(request, port, tls, "DELETE", path, 204)
        request(port, tls, "POST", "/notes/0/send", 404)
        request(port, tls, "POST", path + "/send", 204)
        message_id = find_message(inbox, tls, token)
        cleanup.callback(request, inbox, tls, "DELETE", "/api/v1/messages", 200, {"IDs": [message_id]})
        msg = json.loads(request(inbox, tls, "GET", "/api/v1/message/" + message_id, 200))
        if msg["Subject"] != title:
            raise RuntimeError("Тема письма не соответствует отправленной заметке")
        if title not in msg["Text"] or content not in msg["Text"]:
            raise RuntimeError("В письме отсутствует заголовок или текст отправленной заметки")
        if [addr["Address"] for addr in msg["To"]] != [recipient]:
            raise RuntimeError("Получатель письма не совпадает с MAIL_TO")
    print("Заметка доставлена в Mailpit. Тема, текст и получатель проверены. Тестовые данные удалены.")


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, subprocess.SubprocessError, http.client.HTTPException) as exc:
        sys.exit(f"Ошибка проверки: {exc}")
