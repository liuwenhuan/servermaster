#!/usr/bin/env python3
"""Turns raw app screenshots (1920x1080 PNG, one folder per language) into the site's WebP images and the README PNGs.

usage: process_shots.py RAW_DIR   (RAW_DIR/zh/*.png and RAW_DIR/en/*.png)
The terminal and the file window get example content painted on (the raw captures come from a test rig with no
real host behind them): the terminal output and the two paths in the file window are illustrative.
"""
import os, sys
from PIL import Image, ImageDraw, ImageFont

RAW = sys.argv[1]
ROOT = os.path.normpath(os.path.join(os.path.dirname(__file__), '..', '..'))
MONO = '/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf'
CJK = '/usr/share/fonts/opentype/noto/NotoSansCJK-VF.otf.ttc'

def cjk(size, w=b'Regular'):
    f = ImageFont.truetype(CJK, size, index=2); f.set_variation_by_name(w); return f

TERM = [('cmd', 'uptime'), ('out', ' 15:42:07 up 41 days,  3:12,  1 user,  load average: 0.08, 0.03, 0.01'),
        ('cmd', 'systemctl status nginx'), ('out', '● nginx.service - A high performance web server'),
        ('out', '     Active: active (running) since Tue 2026-11-03 09:14:22 UTC; 1 month 15 days ago'),
        ('out', '   Main PID: 812 (nginx)'), ('cmd', 'df -h /'),
        ('out', 'Filesystem      Size  Used Avail Use% Mounted on'), ('out', '/dev/vda1        50G   18G   30G  36% /'), ('cmd', '')]

def term(im):
    d = ImageDraw.Draw(im); bg = im.getpixel((1000, 400))
    d.rectangle((552, 124, im.width, 1029), fill=bg)
    f = ImageFont.truetype(MONO, 23); y = 150; x = 580
    for kind, text in TERM:
        if kind == 'cmd':
            d.text((x, y), 'root@tokyo-web-01:~# ', font=f, fill=(126, 231, 135))
            px = x + d.textlength('root@tokyo-web-01:~# ', font=f)
            d.text((px, y), text, font=f, fill=(235, 238, 245))
            if text == '':
                d.rectangle((px + 2, y + 2, px + 14, y + 30), fill=(235, 238, 245))
        else:
            d.text((x, y), text, font=f, fill=(150, 160, 178))
        y += 36
    return im

def files(im):
    d = ImageDraw.Draw(im); bgc = im.getpixel((700, 228))
    fr, fb = cjk(23), cjk(23, b'Bold')
    def crumb(x0, x1, segs):
        d.rectangle((x0, 208, x1, 250), fill=bgc); x = x0
        for i, s in enumerate(segs):
            last = i == len(segs) - 1; ft = fb if last else fr
            d.text((x, 229), s, font=ft, fill=(235, 238, 245) if last else (150, 160, 178), anchor='lm'); x += d.textlength(s, font=ft)
            if not last: d.text((x + 10, 229), '›', font=fr, fill=(110, 118, 138), anchor='lm'); x += 30
    crumb(716, 1108, ['/', 'var', 'www', 'html'])
    crumb(1394, 1796, ['/', 'home', 'deep', 'Downloads'])
    return im

for lang in ('zh', 'en'):
    src = os.path.join(RAW, lang)
    out = os.path.join(ROOT, 'website', 'assets', 'img', lang); os.makedirs(out, exist_ok=True)
    readme = os.path.join(ROOT, 'docs', 'screenshots') + ('' if lang == 'en' else '/zh'); os.makedirs(readme, exist_ok=True)
    for fn in sorted(os.listdir(src)):
        if not fn.endswith('.png'): continue
        n = fn[:-4]; im = Image.open(os.path.join(src, fn)).convert('RGB')
        if n == 'term': im = term(im)
        if n == 'files': im = files(im)
        if n == 'phone':
            im.save(os.path.join(out, n + '.webp'), quality=84, method=6)
        else:
            im.resize((1600, 900), Image.LANCZOS).save(os.path.join(out, n + '.webp'), quality=82, method=6)
        sm = im.resize((1280, 720), Image.LANCZOS) if n != 'phone' else im
        sm.save(os.path.join(readme, n + '.png'), optimize=True)
        print(lang, n)
