#!/usr/bin/env python3
"""Measures how much memory and CPU the AeroVault server needs (Linux).

    go build -o aerovault ./cmd/aerovault
    python3 scripts/test/measure.py ./aerovault          # needs Pillow

It starts its own server on port 8099 with an empty, temporary data folder,
does what people do with it, and prints a table. "CPU" is in % of one core.
"""
import concurrent.futures as cf, http.cookiejar, io, json, os, platform, random, subprocess, sys, tempfile, time, urllib.request
from PIL import Image

BIN, URL = os.path.abspath(sys.argv[1]), "http://127.0.0.1:8099"
PHOTOS, BIG = 40, 512 << 20
tmp = tempfile.TemporaryDirectory()
env = dict(os.environ, AV_ADDR="127.0.0.1:8099", AV_HTTPS_ADDR="off", AV_DATA_DIR=tmp.name + "/data",
           AV_BACKUP_DIR=tmp.name + "/backups", AV_BACKUP_TIME="off", AV_UPDATE_CHECK="false",
           GOMEMLIMIT="200MiB")  # as in docker-compose.yml
srv = subprocess.Popen([BIN], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
jar = http.cookiejar.CookieJar()
web = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar), urllib.request.ProxyHandler({}))


def call(method, path, body=None, kind="application/json", length=None):
    if isinstance(body, dict):
        body = json.dumps(body).encode()
    r = urllib.request.Request(URL + path, data=body, method=method, headers={"X-AV": "1", "Content-Type": kind})
    if length:
        r.add_header("Content-Length", str(length))
    n = 0
    with web.open(r, timeout=300) as res:
        while True:
            b = res.read(1 << 20)
            if not b:
                return n
            n += len(b)


def rss(key="VmRSS"):
    for line in open(f"/proc/{srv.pid}/status"):
        if line.startswith(key):
            return int(line.split()[1]) / 1024


def cpu():
    f = open(f"/proc/{srv.pid}/stat").read().rsplit(")", 1)[1].split()
    return (int(f[11]) + int(f[12])) / os.sysconf("SC_CLK_TCK")


def step(name, job, note=lambda r, t: ""):
    try:
        open(f"/proc/{srv.pid}/clear_refs", "w").write("5")  # start the peak again
    except OSError:
        pass
    c, t = cpu(), time.time()
    r = job()
    t = time.time() - t
    c = cpu() - c
    print(f"{name:<38}{rss('VmHWM'):>7.0f} MB{c / t * 100:>8.1f} %   {note(r, t)}", flush=True)


try:
    for _ in range(50):
        try:
            call("GET", "/healthz")
            break
        except OSError:
            time.sleep(0.1)
    call("POST", "/api/setup", {"username": "demo", "password": "demo-pass-12345"})
    call("POST", "/api/files/mkdir", {"path": "/Photos"})

    random.seed(1)
    noise = Image.frombytes("RGB", (504, 378), random.randbytes(504 * 378 * 3)).resize((4032, 3024), Image.BICUBIC)
    b = io.BytesIO()
    noise.save(b, "JPEG", quality=88)
    photo = b.getvalue()  # 12 megapixels, like a phone's

    names = [f"/Photos/IMG_{i:04}.jpg" for i in range(PHOTOS)]
    print(f"{platform.machine()}, {os.cpu_count()} cores, photos of {len(photo) / 1e6:.1f} MB\n")
    print(f"{'':<38}{'memory':>10}{'CPU':>10}")
    step("idle, 10 s", lambda: time.sleep(10))
    pages = ["/", "/assets/app.js", "/assets/app.css", "/api/me", "/api/files?path=/", "/api/files?path=/Photos", "/api/usage"]

    def browse():
        ok, end = 0, time.time() + 8
        while time.time() < end:
            for p in pages:
                try:
                    call("GET", p)
                    ok += 1
                except urllib.error.HTTPError:
                    pass
            time.sleep(1)
        return ok
    step(f"uploading {PHOTOS} photos", lambda: [call("PUT", "/api/files/content?path=" + n + "&overwrite=1", photo, "image/jpeg") for n in names],
         lambda r, t: f"{PHOTOS * len(photo) / t / 1e6:.0f} MB/s")

    def thumbs(kind):
        with cf.ThreadPoolExecutor(6) as ex:  # a browser asks for six at once
            return sum(ex.map(lambda n: call("GET", f"/api/thumb?path={n}{kind}"), names))
    step("small previews, first time", lambda: thumbs(""), lambda r, t: f"{t / PHOTOS * 1000:.0f} ms each")
    step("large previews, first time", lambda: thumbs("&s=preview"), lambda r, t: f"{t / PHOTOS * 1000:.0f} ms each")
    step("the same again, now kept", lambda: thumbs("&s=preview"), lambda r, t: f"{t / PHOTOS * 1000:.1f} ms each")
    step("one person clicking around", browse)

    def chunks():
        c = os.urandom(1 << 20)
        for _ in range(BIG >> 20):
            yield c
    speed = lambda r, t: f"{BIG / t / 1e6:.0f} MB/s"
    step("uploading a 512 MB file", lambda: call("PUT", "/api/files/content?path=/big.bin", chunks(), "application/octet-stream", BIG), speed)
    step("downloading it", lambda: call("GET", "/api/files/content?path=/big.bin"), speed)
    time.sleep(5)
    step("idle afterwards, 10 s", lambda: time.sleep(10))
finally:
    srv.terminate()
    srv.wait()
    tmp.cleanup()
