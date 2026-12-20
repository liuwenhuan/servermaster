#!/usr/bin/env python3
"""Builds the static site into website/<lang>/*.html from website/src/*.json.

    python3 website/tools/build.py

Inputs : website/src/site.<code>.json, website/src/manual.<code>.json, website/config/downloads.json,
         website/assets/ (css, js, img)
Outputs: website/index.html (language redirect), website/<code>/{index,features,download,manual*}.html,
         website/download/SHA256SUMS (only for the packages that are present in website/download/)
No network, no web fonts, no build dependencies: Python 3 standard library only.
"""
import hashlib, html, json, os, re, sys

ROOT = os.path.normpath(os.path.join(os.path.dirname(__file__), '..'))
SRC = os.path.join(ROOT, 'src')
REPO = 'http://github.com/liuwenhuan/servermaster'
RELEASES = REPO + '/releases'
LANGS = [('zh-CN', 'zh'), ('zh-TW', 'zh'), ('en', 'en'), ('es', 'en'), ('pt', 'en'), ('ru', 'en')]  # code, screenshot set
cfg = json.load(open(os.path.join(ROOT, 'config', 'downloads.json'), encoding='utf-8'))
VERSION = cfg['version']
FILES = cfg['files']
esc = html.escape

LOGO = ('<svg viewBox="0 0 32 32" width="30" height="30" aria-hidden="true"><rect width="32" height="32" rx="9" fill="#5a6cff"/>'
        '<path d="M18.6 5 9 17.6h6L13.4 27 23 14.4h-6z" fill="#fff"/></svg>')


def load(name, code):
    with open(os.path.join(SRC, f'{name}.{code}.json'), encoding='utf-8') as f:
        return json.load(f)


def manual_file(cid, first):
    return 'manual.html' if cid == first else f'manual-{cid}.html'


def head(code, site, page, title, desc, others):
    alts = ''.join(f'<link rel="alternate" hreflang="{c}" href="../{c}/{page}">' for c in others)
    return f'''<!doctype html>
<html lang="{site['meta']['htmlLang']}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{esc(title)}</title>
<meta name="description" content="{esc(desc)}">
<meta property="og:title" content="{esc(title)}">
<meta property="og:description" content="{esc(desc)}">
<meta property="og:type" content="website">
<meta name="theme-color" content="#0b0e1a">
<link rel="icon" type="image/svg+xml" href="../assets/favicon.svg">
{alts}
<link rel="stylesheet" href="../assets/site.css">
<script defer src="../assets/site.js"></script>
</head>
<body class="lang-{code}">
'''


def header(code, site, page, active):
    n = site['nav']
    items = [('index.html', n['home'], 'home'), ('features.html', n['features'], 'features'), ('manual.html', n['manual'], 'manual'),
             ('download.html', n['download'], 'download')]
    links = ''.join(f'<a href="{h}"{" aria-current=\"page\"" if k == active else ""}>{esc(t)}</a>' for h, t, k in items)
    opts = ''.join(f'<option value="{c}"{" selected" if c == code else ""}>{esc(NAMES[c])}</option>' for c, _ in LANGS)
    return f'''<a class="skip" href="#main">{esc(site['ui']['skip'])}</a>
<header class="top"><div class="wrap bar">
<a class="brand" href="index.html">{LOGO}<span>ServerMaster</span></a>
<nav class="menu" aria-label="main">{links}<a href="{REPO}" rel="noopener">{esc(n['github'])}</a></nav>
<div class="tools"><label class="sr" for="lang">{esc(site['ui']['language'])}</label><select id="lang" data-page="{page}">{opts}</select></div>
</div></header>
<main id="main">
'''


def footer(code, site):
    f = site['footer']
    return f'''</main>
<footer class="foot"><div class="wrap">
<div class="fl"><a class="brand" href="index.html">{LOGO}<span>ServerMaster</span></a><p>{esc(f['tag'])}</p></div>
<div class="fc"><a href="{REPO}" rel="noopener">{esc(f['repo'])}</a><a href="{RELEASES}" rel="noopener">{esc(f['releases'])}</a><a href="manual.html">{esc(site['nav']['manual'])}</a><a href="download.html">{esc(site['nav']['download'])}</a></div>
<div class="fr"><span>{esc(REPO)}</span><span>v{esc(VERSION)}</span></div>
</div></footer>
</body></html>
'''


def img(code_set, iid, alt, cls='', lazy=True):
    ext = 'webp'
    w, h = (400, 860) if iid == 'phone' else (1600, 900)
    return (f'<img class="{cls}" src="../assets/img/{code_set}/{iid}.{ext}" alt="{esc(alt)}" width="{w}" height="{h}"'
            f'{" loading=\"lazy\"" if lazy else ""} data-zoom>')


# ---------------------------------------------------------------- pages
def page_home(code, shots, site, others):
    h = site['home']
    out = head(code, site, 'index.html', site['meta']['title'], site['meta']['description'], others) + header(code, site, 'index.html', 'home')
    out += f'''<section class="hero wrap"><div class="hero-t">
<p class="eyebrow">{esc(h['eyebrow'])}</p><h1>{esc(h['title'])}</h1><p class="sub">{esc(h['sub'])}</p>
<div class="cta"><a class="btn p" href="download.html">{esc(h['cta_download'])}</a><a class="btn" href="{REPO}" rel="noopener">{esc(h['cta_github'])}</a></div>
<ul class="chips"><li>Windows</li><li>macOS</li><li>Linux</li><li>Android</li></ul></div>
<div class="hero-s">{img(shots, 'overview-net', h['hero_alt'], lazy=False)}</div></section>
'''
    vset = 'zh' if shots == 'zh' else 'en'
    out += (f'<section class="wrap vid"><h2>{esc(h["video_h"])}</h2>'
            f'<video controls preload="metadata" playsinline poster="../assets/video/promo-{vset}.jpg" aria-label="{esc(h["video_label"])}">'
            f'<source src="../assets/video/promo-{vset}.mp4" type="video/mp4"></video>'
            + (f'<p class="note">{esc(h["video_note"])}</p>' if h.get('video_note') else '') + '</section>\n')
    tiles = {'cards': 'overview-net', 'term': 'term', 'files': 'files', 'ai': 'ai-confirm', 'tests': 'tests', 'batch': 'batch'}
    spans = ['w4', 'w2', 'w2', 'w4', 'w3', 'w3']
    out += '<section class="wrap bento">'
    for t, sp in zip(h['tiles'], spans):
        out += (f'<a class="tile {sp} t-{t["id"]}" href="features.html#{t["id"]}"><h3>{esc(t["h"])}</h3><p>{esc(t["p"])}</p>'
                f'<div class="im">{img(shots, tiles[t["id"]], t["alt"])}</div></a>')
    out += '</section><section class="wrap band">'
    for b in h['band']:
        out += f'<div><b>{esc(b["h"])}</b><span>{esc(b["p"])}</span></div>'
    out += f'''</section>
<section class="wrap show"><div class="show-t"><h2>{esc(h['show_h'])}</h2><p>{esc(h['show_p'])}</p></div>
<div class="show-i">{img(shots, 'ai-query', h['show_alt'])}{img(shots, 'ai-confirm', h['show_alt'])}</div></section>
<section class="wrap plats"><div><h2>{esc(h['plats_h'])}</h2><p>{esc(h['plats_p'])}</p></div><a class="btn p" href="download.html">{esc(h['plats_cta'])}</a></section>
'''
    return out + footer(code, site)


def page_features(code, shots, site, others):
    f = site['features']
    out = head(code, site, 'features.html', f"{f['title']} · ServerMaster", f['sub'], others) + header(code, site, 'features.html', 'features')
    out += f'<section class="wrap pagehead"><h1>{esc(f["title"])}</h1><p>{esc(f["sub"])}</p>'
    out += '<ul class="jump">' + ''.join(f'<li><a href="#{i["id"]}">{esc(i["h"])}</a></li>' for i in f['items']) + '</ul></section>'
    imgs = {'cards': 'overview-net', 'details': 'details', 'term': 'term', 'files': 'files', 'ai': 'ai-confirm', 'tests': 'tests',
            'batch': 'batch', 'billing': 'billing', 'phone': 'phone'}
    first = MANUAL_FIRST[code]
    for it in f['items']:
        link = manual_file(it['link'], first)
        li = ''.join(f'<li>{esc(x)}</li>' for x in it['li'])
        phone = ' phone' if it['id'] == 'phone' else ''
        out += (f'<section class="wrap feat{phone}" id="{it["id"]}"><div class="feat-t"><span class="pill">{esc(it["k"])}</span><h2>{esc(it["h"])}</h2>'
                f'<p>{esc(it["p"])}</p><ul>{li}</ul><a class="more" href="{link}">{esc(f["more"])} →</a></div>'
                f'<figure class="feat-i">{img(shots, imgs[it["id"]], it["alt"])}</figure></section>')
    return out + footer(code, site)


def page_download(code, site, others):
    d = site['download']
    out = head(code, site, 'download.html', f"{d['title']} · ServerMaster", d['sub'], others) + header(code, site, 'download.html', 'download')
    out += f'<section class="wrap pagehead"><h1>{esc(d["title"])}</h1><p>{esc(d["sub"])} <span class="ver">{esc(d["version"])}: v{esc(VERSION)}</span></p></section>'
    out += '<section class="wrap dl-grid">'
    osmap = {'win-x64': 'win', 'mac-x64': 'mac', 'mac-arm': 'mac', 'deb': 'linux', 'rpm': 'linux', 'appimage': 'linux', 'android': 'android'}
    for it in d['items']:
        fn = FILES[it['id']]
        size = ''
        path = os.path.join(ROOT, 'download', fn)
        if os.path.isfile(path):
            size = f'<span class="size">{esc(d["size"])}: {os.path.getsize(path) / 1048576:.1f} MB</span>'
        out += (f'<article class="dl" data-os="{osmap[it["id"]]}" id="{it["id"]}"><span class="badge" hidden>{esc(d["detected"])}</span>'
                f'<h3>{esc(it["name"])}</h3><p class="arch">{esc(it["arch"])}</p><p>{esc(it["desc"])}</p><p class="req">{esc(it["req"])}</p>'
                f'<code class="fn">{esc(fn)}</code>{size}<a class="btn p" href="../download/{esc(fn)}" download>{esc(d["button"])}</a></article>')
    out += '</section>'
    out += f'<section class="wrap how"><h2>{esc(d["install_h"])}</h2><div class="how-g">'
    for s in d['install']:
        out += f'<div><h3>{esc(s["h"])}</h3>'
        if 'p' in s:
            out += f'<p>{esc(s["p"])}</p>'
        if 'code' in s:
            c = s['code']
            for k, v in FILES.items():
                c = c.replace('%' + k + '%', v)
            c = c.replace('%deb%', FILES['deb']).replace('%rpm%', FILES['rpm']).replace('%appimage%', FILES['appimage'])
            out += f'<pre class="code" data-copy="{esc(site["ui"]["copy"])}|{esc(site["ui"]["copied"])}"><code>{esc(c)}</code></pre>'
        out += '</div>'
    out += '</div></section>' + mac_section(d, site) + f'<section class="wrap how"><h2>{esc(d["check_h"])}</h2><p>{esc(d["check_p"])}</p>'
    out += f'<pre class="code" data-copy="{esc(site["ui"]["copy"])}|{esc(site["ui"]["copied"])}"><code>{esc(d["check_code"])}</code></pre></section>'
    out += (f'<section class="wrap plats"><div><h2>{esc(d["other_h"])}</h2><p>{esc(d["other_p"])}</p></div>'
            f'<a class="btn" href="{RELEASES}" rel="noopener">{esc(d["other_cta"])}</a></section>')
    return out + footer(code, site)


def mac_section(d, site):
    m = d['mac']
    cp = f'{esc(site["ui"]["copy"])}|{esc(site["ui"]["copied"])}'
    li = lambda xs: '<ol class="steps">' + ''.join(f'<li><div><strong>{esc(x)}</strong></div></li>' for x in xs) + '</ol>'
    return (f'<section class="wrap how mac" id="mac-open"><h2>{esc(m["h"])}</h2><div class="callout">{esc(m["p"])}</div>'
            f'<h3>{esc(m["m1_h"])}</h3>{li(m["m1"])}<h3>{esc(m["m2_h"])}</h3><p>{esc(m["m2_p"])}</p>'
            f'<pre class="code" data-copy="{cp}"><code>{esc(m["code"])}</code></pre>{li(m["m2"])}</section>')


def mac_blocks(d):
    m = d['mac']
    return [{'t': 'callout', 'x': m['p']}, {'t': 'h3', 'x': m['m1_h']}, {'t': 'steps', 'items': [{'title': x, 'x': ''} for x in m['m1']]},
            {'t': 'h3', 'x': m['m2_h']}, {'t': 'p', 'x': m['m2_p']}, {'t': 'code', 'x': m['code']},
            {'t': 'steps', 'items': [{'title': x, 'x': ''} for x in m['m2']]}]


def render_block(b, shots, site, slug):
    t = b['t']
    if t == 'p':
        return f'<p>{esc(b["x"])}</p>'
    if t == 'h3':
        return f'<h3 id="{slug(b["x"])}">{esc(b["x"])}</h3>'
    if t == 'ul':
        return '<ul>' + ''.join(f'<li>{esc(x)}</li>' for x in b['items']) + '</ul>'
    if t == 'steps':
        return '<ol class="steps">' + ''.join(f'<li><div><strong>{esc(s["title"])}</strong>{f"<p>{esc(s['x'])}</p>" if s["x"] else ""}</div></li>' for s in b['items']) + '</ol>'
    if t == 'callout':
        return f'<div class="callout">{esc(b["x"])}</div>'
    if t == 'code':
        return f'<pre class="code" data-copy="{esc(site["ui"]["copy"])}|{esc(site["ui"]["copied"])}"><code>{esc(b["x"])}</code></pre>'
    if t == 'table':
        th = ''.join(f'<th>{esc(x)}</th>' for x in b['head'])
        tr = ''.join('<tr>' + ''.join(f'<td>{esc(c)}</td>' for c in row) + '</tr>' for row in b['rows'])
        return f'<div class="tbl"><table><thead><tr>{th}</tr></thead><tbody>{tr}</tbody></table></div>'
    if t == 'shot':
        cls = 'shot phone' if b['id'] == 'phone' else 'shot'
        return f'<figure class="{cls}">{img(shots, b["id"], b["alt"])}<figcaption>{esc(b["alt"])}</figcaption></figure>'
    raise SystemExit(f'unknown block type {t!r}')


def page_manual(code, shots, site, man, others):
    for s_ in man['sections']:
        for c_ in s_['chapters']:
            if c_['id'] == 'install' and not c_.get('_mac'):
                i_ = next(i for i, b in enumerate(c_['blocks']) if b['t'] == 'steps')
                c_['blocks'][i_ + 1:i_ + 1] = mac_blocks(site['download'])
                c_['_mac'] = True
    chapters = [(s, c) for s in man['sections'] for c in s['chapters']]
    first = chapters[0][1]['id']
    pages = []
    for i, (s, c) in enumerate(chapters):
        fn = manual_file(c['id'], first)
        title = f"{c['title']} · {site['manual']['title']} · ServerMaster"
        out = head(code, site, fn, title, c['lead'], others) + header(code, site, fn, 'manual')
        side = '<aside class="side"><nav aria-label="' + esc(site['manual']['toc']) + '">'
        for s2 in man['sections']:
            side += f'<h4>{esc(s2["title"])}</h4>'
            for c2 in s2['chapters']:
                cur = ' aria-current="page"' if c2['id'] == c['id'] else ''
                side += f'<a href="{manual_file(c2["id"], first)}"{cur}>{esc(c2["title"])}</a>'
        side += '</nav></aside>'
        seen = {}

        def slug(text):
            base = 'h-' + re.sub(r'[^\w]+', '-', text.lower(), flags=re.U).strip('-')[:40]
            seen[base] = seen.get(base, 0) + 1
            return base if seen[base] == 1 else f'{base}-{seen[base]}'
        body = ''.join(render_block(b, shots, site, slug) for b in c['blocks'])
        outline = [(m.group(1), m.group(2)) for m in re.finditer(r'<h3 id="([^"]+)">(.*?)</h3>', body)]
        out_html = ''
        if outline:
            out_html = f'<aside class="outline"><b>{esc(site["manual"]["on_page"])}</b>' + ''.join(f'<a href="#{a}">{t}</a>' for a, t in outline) + '</aside>'
        nav = '<nav class="pn">'
        if i > 0:
            p = chapters[i - 1][1]
            nav += f'<a class="prev" href="{manual_file(p["id"], first)}"><small>← {esc(site["manual"]["prev"])}</small>{esc(p["title"])}</a>'
        else:
            nav += '<span></span>'
        if i < len(chapters) - 1:
            n = chapters[i + 1][1]
            nav += f'<a class="next" href="{manual_file(n["id"], first)}"><small>{esc(site["manual"]["next"])} →</small>{esc(n["title"])}</a>'
        nav += '</nav>'
        out += (f'<div class="wrap man">{side}<article class="doc"><p class="crumb">{esc(site["manual"]["title"])} / {esc(s["title"])}</p>'
                f'<h1>{esc(c["title"])}</h1><p class="lead">{esc(c["lead"])}</p>{body}{nav}'
                f'<p class="vnote">{esc(site["manual"]["version_note"].replace("%version%", VERSION))}</p></article>{out_html}</div>')
        out += footer(code, site)
        pages.append((fn, out))
    return pages


NAMES = {}
MANUAL_FIRST = {}


def main():
    site_all = {c: load('site', c) for c, _ in LANGS}
    man_all = {c: load('manual', c) for c, _ in LANGS}
    for c, _ in LANGS:
        NAMES[c] = site_all[c]['meta']['name']
        MANUAL_FIRST[c] = man_all[c]['sections'][0]['chapters'][0]['id']
        # same structure in every language
        a = [(ch['id'], len(ch['blocks'])) for s in man_all['zh-CN']['sections'] for ch in s['chapters']]
        b = [(ch['id'], len(ch['blocks'])) for s in man_all[c]['sections'] for ch in s['chapters']]
        if a != b:
            sys.exit(f'manual.{c}.json differs in structure from manual.zh-CN.json')
    codes = [c for c, _ in LANGS]
    for code, shots in LANGS:
        out = os.path.join(ROOT, code)
        os.makedirs(out, exist_ok=True)
        for fn in os.listdir(out):
            if fn.endswith('.html'):
                os.remove(os.path.join(out, fn))
        site, man = site_all[code], man_all[code]
        pages = [('index.html', page_home(code, shots, site, codes)), ('features.html', page_features(code, shots, site, codes)),
                 ('download.html', page_download(code, site, codes))] + page_manual(code, shots, site, man, codes)
        for fn, content in pages:
            with open(os.path.join(out, fn), 'w', encoding='utf-8') as f:
                f.write(content)
        print(code, len(pages), 'pages')
    # root: pick a language
    links = ''.join(f'<li><a href="{c}/index.html">{esc(NAMES[c])}</a></li>' for c in codes)
    with open(os.path.join(ROOT, 'index.html'), 'w', encoding='utf-8') as f:
        f.write(f'''<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>ServerMaster</title><meta name="theme-color" content="#0b0e1a"><link rel="icon" type="image/svg+xml" href="assets/favicon.svg">
<link rel="stylesheet" href="assets/site.css"><script src="assets/redirect.js"></script></head>
<body class="root"><main class="wrap pick"><a class="brand">{LOGO}<span>ServerMaster</span></a><ul>{links}</ul></main></body></html>
''')
    # checksums of the packages that are present
    sums = []
    for fn in FILES.values():
        p = os.path.join(ROOT, 'download', fn)
        if os.path.isfile(p):
            h = hashlib.sha256()
            with open(p, 'rb') as f:
                for chunk in iter(lambda: f.read(1 << 20), b''):
                    h.update(chunk)
            sums.append(f'{h.hexdigest()}  {fn}\n')
    with open(os.path.join(ROOT, 'download', 'SHA256SUMS'), 'w') as f:
        f.writelines(sums)
    print('SHA256SUMS:', len(sums), 'packages present')


if __name__ == '__main__':
    main()
