"""Build each sidecar's config and credentials from topology.json."""

import argparse
import fcntl
import hashlib
import json
import os
import secrets
import subprocess
import tempfile
from pathlib import Path
from string import Template


HERE = Path(__file__).resolve().parent


def openssl(*args, data=None):
    return subprocess.run(
        ["openssl", *args], input=data, stdout=subprocess.PIPE, check=True
    ).stdout


def publish(path, data, mode):
    # Rename within the destination volume so readers always see a complete file.
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
        tmp.write(data)
        os.fchmod(tmp.fileno(), mode)
    os.replace(tmp.name, path)


def make_key(path, mode):
    if not path.exists():
        key = openssl(
            "genpkey", "-algorithm", "EC", "-pkeyopt", "ec_paramgen_curve:P-256",
            "-pkeyopt", "ec_param_enc:named_curve",
        )
        publish(path, key, mode)


def ensure_authority(authority):
    key, cert = authority / "ca.key", authority / "ca.crt"
    if cert.exists() and not key.exists():
        raise RuntimeError("ca.key is missing from the existing authority volume")
    make_key(key, 0o600)
    if not cert.exists():
        pem = openssl(
            "req", "-new", "-x509", "-sha256", "-days", "3650",
            "-key", key, "-subj", "/CN=Notes Mesh Development CA",
            "-addext", "basicConstraints=critical,CA:TRUE,pathlen:0",
            "-addext", "keyUsage=critical,keyCertSign,cRLSign",
        )
        publish(cert, pem, 0o644)
    return cert.read_bytes()


def issue(name, service, target, authority, ca):
    key, cert = target / "tls.key", target / "tls.crt"
    make_key(key, 0o640)
    dns = service["dns"]
    san = "DNS:" + dns
    if service.get("localhost"):
        san += ",DNS:localhost,IP:127.0.0.1"
    usage = "serverAuth,clientAuth" if "outbound" in service else "serverAuth"
    extensions = (
        "basicConstraints=critical,CA:FALSE\n"
        "keyUsage=critical,digitalSignature\n"
        f"extendedKeyUsage={usage}\n"
        f"subjectAltName={san}\n"
    ).encode()

    # The receipt binds the deployed files to the CA and current topology.
    # A changed identity, replaced volume, or expiring certificate triggers issuance.
    def receipt():
        return hashlib.sha256(ca + extensions + key.read_bytes() + cert.read_bytes()).digest()

    issued = authority / f"{name}.issued"
    if cert.exists() and issued.exists() and issued.read_bytes() == receipt():
        expires = subprocess.run(
            ["openssl", "x509", "-in", cert, "-noout", "-checkend", str(7 * 86400)],
            stdout=subprocess.DEVNULL,
        )
        if expires.returncode == 0:
            return

    csr = openssl("req", "-new", "-key", key, "-subj", "/CN=" + dns)
    with tempfile.NamedTemporaryFile() as config:
        config.write(extensions)
        config.flush()
        pem = openssl(
            "x509", "-req", "-sha256", "-days", "365",
            "-CA", authority / "ca.crt", "-CAkey", authority / "ca.key",
            "-set_serial", "0x" + secrets.token_hex(16),
            "-extfile", config.name, data=csr,
        )
    publish(cert, pem, 0o644)
    publish(issued, receipt(), 0o600)


class NginxTemplate(Template):
    # Leave native nginx variables such as $peer untouched.
    delimiter = "@"


def nginx_config(service, topology):
    if "outbound" in service:
        outbound = service["outbound"]
        peer = topology[outbound["service"]]
        routes = "\n".join(
            f"        location {path} {{\n"
            f"            proxy_pass http://127.0.0.1:{service['app_port']};\n"
            "        }"
            for path in service["local_routes"]
        )
        template = NginxTemplate((HERE / "ingress.conf.tmpl").read_text())
        return template.substitute(
            service, peer=peer["dns"], peer_port=peer["mtls_port"],
            outbound_port=outbound["port"], routes=routes,
        )
    return NginxTemplate((HERE / "internal.conf.tmpl").read_text()).substitute(service)


def generate(topology, authority, output):
    ca = ensure_authority(authority)
    for name, service in topology.items():
        target = output / name
        target.mkdir(exist_ok=True, parents=True)
        issue(name, service, target, authority, ca)
        publish(target / "ca.crt", ca, 0o644)
        if "app_port" in service:
            publish(target / "nginx.conf", nginx_config(service, topology).encode(), 0o644)
    public = output / "public"
    public.mkdir(exist_ok=True, parents=True)
    publish(public / "ca.crt", ca, 0o644)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--authority", type=Path, default=Path("/authority"))
    parser.add_argument("--output", type=Path, default=Path("/out"))
    args = parser.parse_args()
    args.authority.mkdir(mode=0o700, exist_ok=True, parents=True)
    with (args.authority / ".lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        generate(json.loads((HERE / "topology.json").read_text()), args.authority, args.output)
