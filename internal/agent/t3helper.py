# Runs on the machine of a T3 Code server, for the t3 tool of the agent.
# Usage: python3 - ACTION [ARG...]; text arguments come base64-encoded.
import base64, calendar, concurrent.futures, glob, json, os, sqlite3, subprocess, sys, time

home = os.path.expanduser("~/.t3")


def t3(*args, stdin=None):
    bins = sorted(glob.glob(home + "/runtime/versions/*/t3"),
                  key=lambda p: [int(x) if x.isdigit() else 0 for x in p.split("/")[-2].split(".")])
    if not bins:
        sys.exit("T3 Code is not installed on this machine")
    r = subprocess.run([bins[-1], *args], input=stdin, capture_output=True, text=True, timeout=60)
    if r.returncode != 0:
        sys.exit((r.stderr or r.stdout).strip()[-500:])
    return r.stdout


def projects():
    db = sqlite3.connect("file:" + home + "/userdata/statev2.sqlite?mode=ro", uri=True, timeout=10)
    rows = db.execute("select project_id, title, workspace_root from projection_projects"
                      " where deleted_at is null and archived_at is null order by updated_at desc").fetchall()
    return [{"id": r[0], "title": r[1], "root": r[2]} for r in rows]


def project(name):
    ps = projects()
    for p in ps:
        if name in (p["id"], p["root"]) or p["title"].lower() == name.lower():
            return p
    found = [p for p in ps if name.lower() in p["title"].lower()]
    if len(found) == 1:
        return found[0]
    sys.exit("no single project matches %r; projects: %s" % (name, ", ".join(p["title"] for p in ps)))


def threads(p):
    return json.loads(t3("thread", "list", "--project", p["id"], "--json"))


def updated(t):
    return calendar.timegm(time.strptime(t["updatedAt"][:19], "%Y-%m-%dT%H:%M:%S"))


def line(t, p=None):
    s = "%s  %s  [%s%s]  updated %s" % (t["threadId"], t["title"][:70], t["status"],
                                        ", waits for input" if t.get("waitingForInput") else "",
                                        time.strftime("%Y-%m-%d %H:%M", time.localtime(updated(t))))
    prs = [pr["url"] for pr in t.get("pullRequests") or [] if pr.get("state") == "open"]
    if prs:
        s += "  open PRs: " + " ".join(prs)
    return (p["title"] + ": " if p else "") + s


def text(arg):
    if arg == "_":  # empty
        return ""
    return base64.b64decode(arg).decode()


act, args = sys.argv[1], sys.argv[2:]
if act == "projects":
    for p in projects():
        print("%s  %s  (%s)" % (p["title"], p["root"], p["id"]))
elif act == "threads":
    p = project(text(args[0]))
    ts = [t for t in threads(p) if not t.get("parentThreadId")]  # skip delegate children
    for t in ts[: int(args[1])]:
        print(line(t))
elif act == "read":
    d = json.loads(t3("thread", "show", text(args[0]), "--json", "--messages", args[1]))
    t = d["thread"]
    print(line(t))
    for m in d.get("messages") or []:
        print("\n%s: %s" % (m["role"], m["text"].strip()[-2500:]))
elif act == "start":
    p = project(text(args[0]))
    title = ["--title", text(args[2])] if text(args[2]) else []
    print(t3("thread", "start", *title, p["id"], "-", stdin=text(args[1])))
elif act == "send":
    print(t3("thread", "send", text(args[0]), "-", stdin=text(args[1])) or "sent")
elif act == "attention":
    since = time.time() - float(args[0]) * 3600
    ps = projects()
    with concurrent.futures.ThreadPoolExecutor(8) as pool:
        lists = list(pool.map(lambda p: (p, threads(p)), ps))
    out = []
    for p, ts in lists:
        for t in ts:
            if t.get("parentThreadId") or t.get("settled") or t.get("snoozed"):
                continue
            when = updated(t)
            if t.get("waitingForInput") or (when >= since and t["status"] in ("completed", "failed", "interrupted", "idle")):
                out.append((t.get("waitingForInput", False), when, line(t, p)))
    out.sort(key=lambda x: (not x[0], -x[1]))
    print("\n".join(o[2] for o in out[:40]) or "No thread needs the human.")
else:
    sys.exit("unknown action " + act)
