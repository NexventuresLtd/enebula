#!/usr/bin/env python3
"""Read-only audit: does any nginx site on this server serve secret files (.env, .git, keys, dumps, backups)?

Run on the server as root, from anywhere:

    sudo python3 -I /opt/enebula/releases/current/deploy/nginx-audit.py

1. Reads the full configuration nginx is using (`nginx -T`): every site, not only Enebula Charge's.
2. Lists each site with the folders it serves files from, and flags risky settings
   (directory listings, broad web roots, the alias off-by-slash mistake, no rule blocking hidden files).
3. Looks for secret files inside every served folder.
4. Requests each secret file through nginx on this machine, with the site's own host name, and compares the first
   bytes of the answer with the file. Only a real match counts as EXPOSED: a site that answers 200 with its own web
   page is not serving the file.

It changes nothing and never prints a file's contents, only paths, sizes and status codes.
Options: --config FILE (audit a saved `nginx -T` output or a config file instead), --no-fetch (skip step 4).
Exit code 1 if anything is exposed.
"""
import os
import re
import stat
import subprocess
import sys
import uuid
from urllib.parse import quote

SECRET_FILE = re.compile(
    r"^(\.env.*|.+\.env|\.htpasswd|\.npmrc|\.pypirc|\.pgpass|\.netrc|\.git-credentials|\.bash_history|"
    r"id_rsa.*|id_ed25519.*|id_ecdsa.*|.+\.pem|.+\.key|.+\.p12|.+\.pfx|.+\.jks|.+\.keystore|key\.properties|"
    r".*service[-_]account.*\.json|credentials.*\.json|.+\.sql|.+\.sql\.gz|.+\.dump|.+\.bak(\..*)?|.+\.backup|"
    r".+\.old|.+\.swp|.+~|wp-config\.php.+|docker-compose.*\.ya?ml|.+\.log)$",
    re.I,
)
LOW = re.compile(r"\.(example|sample|dist|template)$|\.log$|docker-compose", re.I)
# folders whose presence is the problem; only a few known files inside are requested
SECRET_DIRS = {".git": ["HEAD", "config"], ".svn": ["entries", "wc.db"], ".hg": ["hgrc"], ".ssh": None,
               ".aws": ["credentials"], ".docker": ["config.json"], "secrets": None, ".secrets": None}
SKIP_DIRS = {"node_modules", ".cache", "proc", "sys"}
BROAD_ROOTS = {"/", "/root", "/home", "/etc", "/opt", "/var", "/var/www", "/srv", "/usr", "/tmp", "/var/lib"}
SCAN_CAP = 300_000  # files looked at per served folder
FETCH_CAP = 300  # requests per site


# ── parse nginx configuration ───────────────────────────────────────────────
def tokens(text):
    i, n = 0, len(text)
    while i < n:
        c = text[i]
        if c == "#":
            j = text.find("\n", i)
            j = n if j < 0 else j
            m = re.match(r"#\s*configuration file (.+?):?\s*$", text[i:j])
            if m:
                yield "file", m.group(1)
            i = j
        elif c.isspace():
            i += 1
        elif c in "{};":
            yield c, None
            i += 1
        elif c in "\"'":
            j, buf = i + 1, []
            while j < n and text[j] != c:
                if text[j] == "\\" and j + 1 < n:
                    buf.append(text[j + 1])
                    j += 2
                    continue
                buf.append(text[j])
                j += 1
            yield "w", "".join(buf)
            i = j + 1
        else:
            j = i
            while j < n and not text[j].isspace() and text[j] not in "{};":
                if text[j] == "$" and j + 1 < n and text[j + 1] == "{":
                    k = text.find("}", j)
                    j = k + 1 if k > 0 else j + 1
                    continue
                j += 1
            yield "w", text[i:j]
            i = j


def parse(text):
    root = {"name": "main", "args": [], "dirs": [], "blocks": [], "file": None}
    stack, words, f = [root], [], None
    for kind, val in tokens(text):
        if kind == "file":
            f = val
        elif kind == "w":
            words.append(val)
        elif kind == ";":
            if words:
                stack[-1]["dirs"].append((words[0], words[1:]))
            words = []
        elif kind == "{":
            b = {"name": words[0] if words else "", "args": words[1:], "dirs": [], "blocks": [], "file": f}
            stack[-1]["blocks"].append(b)
            stack.append(b)
            words = []
        elif kind == "}":
            if len(stack) > 1:
                stack.pop()
            words = []
    return root


def directive(block, name):
    return [args for d, args in block["dirs"] if d == name]


def first(block, name):
    v = directive(block, name)
    return v[-1] if v else None


def blocks(block, name):
    return [b for b in block["blocks"] if b["name"] == name]


def listens(server):
    out = []
    for args in directive(server, "listen") or [["80"]]:
        a = args[0]
        if a.startswith("unix:"):
            continue
        ssl = any(x in ("ssl", "quic") for x in args[1:])
        m = re.match(r"^(?:\[(.+)\]|([^:\[\]]+)):(\d+)$", a)
        if m:
            addr, port = (m.group(1) or m.group(2)), int(m.group(3))
        elif a.isdigit():
            addr, port = "*", int(a)
        else:
            addr, port = a, 80
        if port == 443 and not args[1:]:
            ssl = True
        out.append((addr, port, ssl))
    return out


def walk_locations(block, inherited_root, out, server_root_src):
    """Every location with the folder it serves from: (location args, kind, folder, serves_files)."""
    for loc in blocks(block, "location"):
        args = loc["args"]
        alias = first(loc, "alias")
        root = first(loc, "root")
        passes = any(directive(loc, p) for p in ("proxy_pass", "fastcgi_pass", "uwsgi_pass", "grpc_pass", "scgi_pass"))
        returns = bool(directive(loc, "return"))
        if alias:
            out.append({"loc": args, "kind": "alias", "dir": alias[0], "static": not (passes or returns), "node": loc})
        elif root:
            out.append({"loc": args, "kind": "root", "dir": root[0], "static": not (passes or returns), "node": loc})
        else:
            out.append({"loc": args, "kind": "inherited", "dir": inherited_root, "static": not (passes or returns), "node": loc})
        walk_locations(loc, (root[0] if root else inherited_root), out, server_root_src)


def denies_hidden(server):
    """A location like `~ /\\.` (or `~ /\\.(?!well-known)`) that denies or returns 4xx."""
    def visit(b):
        for loc in blocks(b, "location"):
            pat = " ".join(loc["args"])
            if re.search(r"/\\\.", pat) and (directive(loc, "deny") or any(r and r[0].startswith("4") for r in directive(loc, "return"))):
                return True
            if visit(loc):
                return True
        return False
    return visit(server)


# ── look for secrets on disk ───────────────────────────────────────────────
def scan(folder):
    found, seen, truncated = [], 0, False
    if not os.path.isdir(folder):
        return found, truncated
    for dirpath, dirnames, filenames in os.walk(folder, followlinks=False):
        for dn in list(dirnames):
            if dn in SECRET_DIRS:
                found.append((os.path.join(dirpath, dn), "dir"))
                dirnames.remove(dn)
            elif dn in SKIP_DIRS:
                dirnames.remove(dn)
        for fn in filenames:
            seen += 1
            if SECRET_FILE.match(fn):
                found.append((os.path.join(dirpath, fn), "file"))
        if seen > SCAN_CAP:
            truncated = True
            break
    return found, truncated


def probe_files(path, kind):
    """The files to request for one finding (a secret folder is checked through a few known files)."""
    if kind == "file":
        return [path]
    names = SECRET_DIRS.get(os.path.basename(path))
    out = []
    if names:
        out = [os.path.join(path, x) for x in names if os.path.isfile(os.path.join(path, x))]
    if not out:
        try:
            out = [os.path.join(path, x) for x in sorted(os.listdir(path)) if os.path.isfile(os.path.join(path, x))][:3]
        except OSError:
            pass
    return out


def world_readable(path):
    try:
        return bool(os.stat(path).st_mode & stat.S_IROTH)
    except OSError:
        return False


# ── request through nginx on this machine ─────────────────────────────────
def fetch(host, addr, port, ssl, path):
    scheme = "https" if ssl else "http"
    target = "127.0.0.1" if addr in ("*", "0.0.0.0") else ("::1" if addr == "::" else addr)
    resolve = f"{host}:{port}:{'[' + target + ']' if ':' in target else target}"
    cmd = ["curl", "-sk", "--max-time", "8", "-r", "0-1023", "--resolve", resolve, "-o", "-", "-w", "\n__STATUS__%{http_code}",
           f"{scheme}://{host}:{port}{quote(path)}"]
    try:
        p = subprocess.run(cmd, capture_output=True, timeout=15)
    except (OSError, subprocess.TimeoutExpired):
        return None, b""
    body, _, status = p.stdout.rpartition(b"\n__STATUS__")
    try:
        return int(status), body
    except ValueError:
        return None, b""


def verdict(status, body, file_path, fallback):
    if status is None:
        return "could not test"
    if status not in (200, 206):
        return f"blocked ({status})"
    try:
        with open(file_path, "rb") as fh:
            head = fh.read(64)
    except OSError:
        head = None
    if head and body.startswith(head):
        return "EXPOSED"
    if head == b"" and body == b"":
        return "EXPOSED (empty file served)"
    if fallback is not None and body[:200] == fallback[:200]:
        return f"not served ({status} is the site's own page)"
    return f"answered {status} with other content (check by hand)"


# ── main ──────────────────────────────────────────────────────────────────
def main():
    argv = sys.argv[1:]
    fetch_on = "--no-fetch" not in argv
    if "--config" in argv:
        with open(argv[argv.index("--config") + 1], encoding="utf-8", errors="replace") as fh:
            text = fh.read()
    else:
        if os.geteuid() != 0:
            print("Run as root (sudo): nginx -T and the served folders need it.")
            return 2
        p = subprocess.run(["nginx", "-T"], capture_output=True, text=True)
        if p.returncode != 0:
            print("nginx -T failed:\n" + p.stderr.strip())
            return 2
        text = p.stdout

    # `nginx -T` may start with status lines ("… syntax is ok"); the configuration starts at the first file marker
    start = re.search(r"^#\s*configuration file ", text, re.M)
    if start:
        text = text[start.start():]
    conf = parse(text)
    https = blocks(conf, "http")
    servers = [(h, s) for h in https for s in blocks(h, "server")]
    print(f"nginx sites found: {len(servers)}\n")
    if not servers:
        print("No server blocks found: the configuration could not be read, so nothing was checked.")
        return 2

    exposed, warnings, tested, untested = [], [], 0, []
    for h, s in servers:
        names = [n for args in directive(s, "server_name") for n in args] or ["_"]
        host = next((n for n in names if n not in ("_", "") and not n.startswith("~")), None)
        if host and host.startswith("*."):
            host = "audit" + host[1:]
        if host and host.startswith("."):
            host = host[1:]
        lst = listens(s)
        http_root = (first(h, "root") or ["/usr/share/nginx/html"])[0]
        server_root = (first(s, "root") or [http_root])[0]
        locs = []
        walk_locations(s, server_root, locs, None)
        label = f"{', '.join(names)}  [{', '.join(f'{p}{'/ssl' if x else ''}' for _, p, x in lst)}]  ({s['file'] or 'config'})"
        print("─" * 100 + "\n" + label)

        # folders this site can serve files from
        root_location = next((l for l in locs if l["loc"] in (["/"], ["^~", "/"])), None)
        folders = []
        if root_location is None or root_location["static"]:
            folders.append(("root", server_root, "/"))
        for l in locs:
            if not l["static"] or l["kind"] == "inherited" and l["dir"] == server_root:
                continue
            lp = l["loc"][-1] if l["loc"] else ""
            if l["kind"] == "alias":
                if l["loc"] and l["loc"][0] in ("~", "~*"):
                    warnings.append(f"{names[0]}: regex location {' '.join(l['loc'])} uses alias {l['dir']} — check by hand")
                    continue
                if not lp.endswith("/") and l["dir"].endswith("/"):
                    warnings.append(f"{names[0]}: `location {lp}` has alias {l['dir']} with a trailing slash — "
                                    f"'{lp}../' can reach the parent folder of {l['dir']} (off-by-slash)")
                folders.append(("alias", l["dir"], lp))
            elif l["kind"] == "root":
                folders.append(("root", l["dir"], "/"))
        seen_f = set()
        folders = [f for f in folders if not (f in seen_f or seen_f.add(f))]
        for kind, d, prefix in folders:
            note = ""
            if "$" in d:
                note = "  ← built from a variable, checked by hand only"
                warnings.append(f"{names[0]}: {kind} {d} depends on a variable — check which folders it can reach")
            elif os.path.normpath(d) in BROAD_ROOTS:
                note = "  ← BROAD: serves a system or shared folder"
                warnings.append(f"{names[0]}: {kind} {d} is a broad folder (other projects' files live under it)")
            print(f"  serves  {kind:5} {d}{'' if prefix == '/' else '  at ' + prefix}{note}")
        if any(directive(b, "autoindex") and directive(b, "autoindex")[-1] == ["on"] for b in [s] + [l["node"] for l in locs]) or \
                (directive(h, "autoindex") and directive(h, "autoindex")[-1] == ["on"]):
            print("  autoindex on  ← directory listings are enabled")
            warnings.append(f"{names[0]}: autoindex on (folder listings visible)")
        if not denies_hidden(s):
            print("  no rule blocking hidden files (/.env, /.git)")

        if not lst:
            continue
        fallback = None
        if fetch_on and host:
            addr, port, ssl = lst[0]
            _, fallback = fetch(host, addr, port, ssl, f"/audit-{uuid.uuid4().hex}")
        requests = 0
        for kind, d, prefix in folders:
            if "$" in d:
                continue
            found, truncated = scan(d)
            if truncated:
                warnings.append(f"{names[0]}: {d} has more than {SCAN_CAP} files; only the first part was searched")
            if os.path.isfile(d) and SECRET_FILE.match(os.path.basename(d)):  # `location = /x { alias /path/.env; }`
                found.append((d, "file"))
            for path, fkind in found:
                for fp in probe_files(path, fkind):
                    if kind == "alias":
                        if os.path.isfile(d):
                            url = prefix
                        else:
                            url = (prefix if prefix.endswith("/") else prefix + "/") + os.path.relpath(fp, d).replace(os.sep, "/")
                    else:
                        url = "/" + os.path.relpath(fp, d).replace(os.sep, "/")
                    sev = "low " if LOW.search(os.path.basename(fp)) else "HIGH"
                    perm = "  world-readable" if world_readable(fp) else ""
                    if not fetch_on or not host:
                        why = "not requested (--no-fetch)" if not fetch_on else "not requested (no usable server_name)"
                        untested.append(fp)
                        print(f"  [{sev}] {url}  ←  {fp}  : {why}{perm}")
                        continue
                    if requests >= FETCH_CAP:
                        untested.append(fp)
                        continue
                    requests += 1
                    tested += 1
                    results = []
                    for addr, port, ssl in {(a, p, x) for a, p, x in lst}:
                        st, body = fetch(host, addr, port, ssl, url)
                        results.append((f"{port}{'/ssl' if ssl else ''}", verdict(st, body, fp, fallback)))
                    worst = next((r for r in results if r[1].startswith("EXPOSED")), None)
                    if worst:
                        exposed.append(f"{'https' if '/ssl' in worst[0] else 'http'}://{host}{url}  ←  {fp}")
                    shown = "; ".join(f"{p}: {v}" for p, v in results)
                    print(f"  [{sev}] {url}  ←  {fp}  : {shown}{perm}")
        if requests >= FETCH_CAP:
            warnings.append(f"{names[0]}: stopped after {FETCH_CAP} requests; the rest were not requested")

    print("\n" + "═" * 100)
    print(f"Requested through nginx: {tested}   not requested: {len(untested)}")
    if warnings:
        print("\nWarnings (settings worth fixing even if nothing leaks today):")
        for w in dict.fromkeys(warnings):
            print("  • " + w)
    if exposed:
        print(f"\nEXPOSED ({len(exposed)}): these files are downloadable from the internet right now:")
        for e in exposed:
            print("  ✗ " + e)
        print("\nBlock them now, then rotate every secret in them: anything already served may have been copied.")
        return 1
    print("\nNo secret file was served through nginx." if fetch_on else "\nFiles were not requested (--no-fetch).")
    return 0


if __name__ == "__main__":
    sys.exit(main())
