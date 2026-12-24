"""Draws the made-up landscapes of the demo (needs numpy, Pillow and ffmpeg).

    python3 demo/pictures.py            writes demo/files/ and demo/thumbs/
"""
import os, subprocess, sys
import numpy as np
from PIL import Image, ImageFilter

HERE = os.path.dirname(os.path.abspath(__file__))
OUT, TH = HERE + "/files", HERE + "/thumbs"


def ridge(w, rng, rough, peak):
    """A mountain line: noise of falling size, added up."""
    x = np.linspace(0, 1, w)
    y = np.zeros(w)
    amp, n = 1.0, 3
    while n < w / 3:
        y += amp * np.interp(x, np.linspace(0, 1, n + 1), rng.uniform(-1, 1, n + 1))
        amp *= rough
        n *= 2
    return (y - y.min()) / (y.max() - y.min()) * peak


def scene(name, seed, sky, far, near, sun=None, stars=False, water=False, snow=False, size=(1600, 1067), layers=5, trees=True):
    W, H = size
    rng = np.random.default_rng(seed)
    c = lambda s: np.array([int(s[i:i + 2], 16) for i in (0, 2, 4)], float)
    stops = [c(s) for s in sky]
    t = np.linspace(0, len(stops) - 1.001, H)
    i = t.astype(int)
    f = (t - i)[:, None]
    f = f * f * (3 - 2 * f)
    img = np.repeat((np.array(stops)[i] * (1 - f) + np.array(stops)[i + 1] * f)[:, None, :], W, 1)
    yy, xx = np.mgrid[0:H, 0:W]
    if stars:
        for _ in range(900):
            x, y, b = rng.integers(0, W), rng.integers(0, int(H * .7)), rng.uniform(40, 200)
            img[y, x] += b
            if b > 170:
                img[max(0, y - 1):y + 2, max(0, x - 1):x + 2] += b * .4
    if sun:
        sx, sy, r, col = sun[0] * W, sun[1] * H, sun[2] * H, c(sun[3])
        d = np.hypot(xx - sx, yy - sy)
        glow = np.exp(-d / (r * 5))[..., None] * .65
        img = img * (1 - glow) + col * glow
        disc = np.clip(r - d, 0, 1.5)[..., None] / 1.5
        img = img * (1 - disc) + (col * .3 + 255 * .7) * disc
    # soft clouds
    cl = Image.fromarray((rng.random((22, 5)) * 255).astype("uint8")).resize((W, H), Image.BICUBIC)
    cl = np.clip((np.asarray(cl, float) / 255 - .5) * 1.1, 0, .06 if stars else .22)[..., None] * np.linspace(1, 0, H)[:, None, None]
    img = img * (1 - cl) + 255 * cl * .8 + img * cl * .2
    horizon = int(H * (.68 if water else 1))
    for k in range(layers):
        a = k / (layers - 1)
        base = horizon * (.62 + .36 * a) if not water else horizon * (.78 + .22 * a)
        line = base - ridge(W, rng, .5 - .06 * a, H * (.36 - .2 * a))
        if trees and k == layers - 1 and not water:
            for _ in range(W // 7):
                x, h = rng.integers(0, W), rng.integers(H // 40, H // 13)
                hw = max(2, int(h * .24))
                xs = np.arange(max(0, x - hw), min(W, x + hw))
                line[xs] = np.minimum(line[xs], line[x] - h * (1 - abs(xs - x) / hw) + 4)
        col = c(far) * (1 - a) + c(near) * a
        m = np.clip(yy - line[None, :], 0, 1)[..., None]
        shade = 1 + .1 * np.clip((yy - line[None, :]) / (H * .3), 0, 1)[..., None] * (1 if k < layers - 1 else -1)
        slope = np.convolve(np.pad(np.gradient(line), 30, "edge"), np.ones(61) / 61, "valid")
        light = 1 + np.clip(-slope, -1, 1)[None, :, None] * .1 * (1 - a * .5)
        body = np.broadcast_to(col, img.shape) * shade * light
        if snow and k < 3:
            depth = (yy - line[None, :]) / (H * (.1 - .025 * k))
            s = np.clip(1.1 - depth - np.interp(np.arange(W), np.arange(0, W + 9, 9), rng.random(len(np.arange(0, W + 9, 9))))[None, :] * .5, 0, 1)[..., None]
            body = body * (1 - s) + np.array([236, 242, 250]) * light * s
        img = img * (1 - m) + body * m
    if water:
        n = H - horizon
        src = np.clip(horizon - 1 - (np.arange(n) * 1.35).astype(int), 0, horizon - 1)
        ref = img[src]
        shift = (np.sin(np.arange(n) ** .8 * .9) * np.linspace(0, 9, n)).astype(int)
        for y in range(n):
            ref[y] = np.roll(ref[y], shift[y], 0)
        dim = np.linspace(.86, .55, n)[:, None, None]
        img[horizon:] = ref * dim + c(near) * (1 - dim)
    img += rng.normal(0, 2.2, (H, W, 1))
    im = Image.fromarray(np.clip(img, 0, 255).astype("uint8")).filter(ImageFilter.GaussianBlur(.6))
    save(im, name)


def save(im, name):
    os.makedirs(os.path.dirname(OUT + "/" + name), exist_ok=True)
    im.save(OUT + "/" + name, quality=80, optimize=True, progressive=True)
    thumb(im, name)


def thumb(im, name):
    t = im.copy()
    t.thumbnail((480, 480), Image.LANCZOS)
    t.convert("RGB").save(TH + "/" + name.replace("/", "_") + ".jpg", quality=76, optimize=True)


def main():
    os.makedirs(TH, exist_ok=True)
    os.makedirs(OUT, exist_ok=True)
    N, I = "Photos/Norway/", "Photos/Iceland/"
    scene(N + "Fjord at dawn.jpg", 3, ["2b3a67", "b56b8a", "ffc89a"], "9a7fa0", "1c2640", (.68, .5, .03, "ffd2a0"), water=True)
    scene(N + "Blue hour.jpg", 8, ["0d1b3d", "2f5388", "9cc3dd"], "6d93b8", "0c1a2e", snow=True)
    scene(N + "Above the clouds.jpg", 14, ["3f7fc4", "9cc9ec", "f3e6d8"], "a9bfd4", "2b4a5e", (.25, .3, .035, "fff2cc"), snow=True)
    scene(N + "Northern night.jpg", 21, ["04081a", "0c2140", "1d5a5c"], "1d3b4c", "040a12", stars=True)
    scene(N + "Lake mirror.jpg", 27, ["4a90c8", "a8d4ea", "eef3e6"], "7fa3a8", "1f3b34", water=True, snow=True)
    scene(I + "Red evening.jpg", 33, ["3a1b4e", "c0474f", "ffb35c"], "a5566a", "1d1024", (.4, .58, .045, "ffcf70"))
    scene(I + "Green valley.jpg", 41, ["6fb3dc", "c5e4ee", "f7f3df"], "8fb79a", "1f4a2c", (.8, .25, .03, "fff6d0"))
    scene(I + "Cold coast.jpg", 46, ["7c93a6", "b7c6cf", "e3e4de"], "8798a3", "26343c", water=True)
    scene(I + "Stars over camp.jpg", 52, ["060818", "1b1d4a", "51366e"], "33305c", "07060f", stars=True, size=(1067, 1600))
    scene("Photos/Autumn walk.jpg", 60, ["d9a066", "f2cf9b", "fbeed6"], "c98f5e", "4a2a18", (.55, .3, .04, "fff0c0"))
    scene("Photos/Morning mist.jpg", 66, ["b9c7d3", "dde3e4", "f4ece0"], "c3ccd0", "4b5f62", size=(1067, 1600))
    scene("Photos/Summer ridge.jpg", 73, ["2f86d6", "8cc8f2", "e8f5fb"], "7ba7c9", "23502f")
    # two clips that pan over a picture; H.264 so every browser plays them
    os.makedirs(OUT + "/Videos", exist_ok=True)
    for name, src, day in (("Fjord timelapse.mp4", N + "Fjord at dawn.jpg", 0), ("Night sky.mp4", N + "Northern night.jpg", 1)):
        vf = "scale=1600:-2,crop=960:540:x='(iw-960)*t/8':y=%d,hue=b='0.6*sin(t*0.6)'" % (240 if day == 0 else 160)
        subprocess.run(["ffmpeg", "-v", "error", "-y", "-loop", "1", "-t", "8", "-r", "25", "-i", OUT + "/" + src, "-vf", vf, "-c:v", "libx264",
                        "-crf", "27", "-preset", "slow", "-pix_fmt", "yuv420p", "-movflags", "+faststart", OUT + "/Videos/" + name], check=True)
        p = OUT + "/Videos/.f.png"
        subprocess.run(["ffmpeg", "-v", "error", "-y", "-ss", "2", "-i", OUT + "/Videos/" + name, "-frames:v", "1", p], check=True)
        thumb(Image.open(p), "Videos/" + name)
        os.remove(p)


main()
