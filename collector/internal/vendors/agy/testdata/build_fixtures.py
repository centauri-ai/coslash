#!/usr/bin/env python3
"""Build agy-fixtures/v2 from synthetic agy stores.

Only conversations listed in SCENARIOS are copied (synthetic test sessions,
never working sessions). Each scenario becomes a fake HOME:

  <scenario>/home/.gemini/antigravity-cli/conversation_summaries.db
  <scenario>/home/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript_full.jsonl
  <scenario>/expected.json

expected.json is derived from the transcript with the agy-04 parsing rules, so
this script is also the reference implementation of those rules.

Usage:
  python3 -I build_fixtures.py --sources DIR --out DIR   # build
  python3 -I build_fixtures.py --out DIR --check         # re-derive expected.json and diff
"""
import argparse, glob, hashlib, json, os, re, shutil, sqlite3, sys

SCENARIOS = {
    # scenario: (agy version, source store key, [conversation ids])
    "v153-simple": ("1.5.3", "home-store", ["c6dbb731-3fb5-4aa4-8c46-9a5712ee1d9b"]),
    "v153-read-edit": ("1.5.3", "home-store", ["2887aa4e-efec-4196-85df-33f7c7850efd"]),
    "v1520-parallel-cancel": ("1.5.20", "home-store", ["dc655c35-b101-4607-a2e5-acb4c06839d0"]),
    "v1520-resume": ("1.5.20", "home-store", ["201e1d6a-c524-402b-9403-46a638a97158"]),
    "v1520-denied-command": ("1.5.20", "home-store", ["b27beadf-02f7-4ad0-87f8-e023b24f9916"]),
    "v1520-subagent": ("1.5.20", "home-store", ["0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b", "99ca62ba-35cf-42e2-b6e4-c03b494061e9"]),
    "v1520-killed-placeholder": ("1.5.20", "home-store", ["d0267da4-52f0-4a03-b95c-5fb247c0a09a"]),
    "v1520-sandbox-like": ("1.5.20", "sbhome", ["5fc08f55-c6c8-428e-bfe0-9a8022540eeb"]),
    "v1520-symlink-source": ("1.5.20", "sbws", ["d762e45b-8a4f-4429-b176-7708ade365ce"]),
    "v1520-edit-loop": ("1.5.20", "gen", ["@edit-loop"]),
    "v1520-long": ("1.5.20", "gen", ["@long"]),
    "v1520-tool-error": ("1.5.20", "gen", ["@background"]),
}
LOGS = os.path.join(".system_generated", "logs", "transcript_full.jsonl")
EFFORT = re.compile(r"-(low|medium|high|xhigh)$")
SETTINGS = re.compile(r"from .*? to (.+?) \((?:Low|Medium|High|XHigh)\)")
TAG = re.compile(r"<([A-Z_]+)>\n?(.*?)\n?</\1>", re.S)

ANON = [
    (re.compile(r"/tmp/claude-[0-9]+/[^\s\"')\]]*?/scratchpad/agy/(?:repo|ws|sbws)"), "/home/dev/repo"),
    (re.compile(r"/home/he_lu_centauri_ai_tech/work/agy-delivery/gen/[a-z-]+"), "/home/dev/repo"),
    (re.compile(r"/home/he_lu_centauri_ai_tech"), "/home/dev"),
    (re.compile(r"-home-he-lu-centauri-ai-tech[^\s\"'/]*"), "-home-dev"),
    (re.compile(r"/tmp/claude-[0-9]+[^\s\"']*"), "/tmp/dev"),
]
PRIVACY = re.compile(r"he[-_]lu|/tmp/claude-|centauri-ai-hlu|ya29\.|AIza|BEGIN PRIVATE|[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+\.[a-z]{2,}")


def anon(text):
    for rx, rep in ANON:
        text = rx.sub(rep, text)
    return text


def normalize_model(m):
    return EFFORT.sub("", m or "")


def model_from_settings(text):
    m = SETTINGS.search(text or "")
    if not m:
        return ""
    return m.group(1).strip().lower().replace(" ", "-")


def parse(lines, live=False):
    """Reference implementation of the agy-04 rules (non-live unless live=True)."""
    r = dict(title="", userTurns=0, toolCalls=0, pairedResults=0, cancelledCalls=0, inFlightCalls=0,
             errors=0, systemMessages=0, tokens=dict(input=0, output=0, cacheRead=0), modelsByCall=[], fileEdits=[])
    queue, settings_model = [], ""
    def flush_cancelled():
        r["cancelledCalls"] += len(queue); queue.clear()
    for d in lines:
        t, st = d.get("type"), d.get("status")
        if t == "USER_INPUT":
            flush_cancelled()
            r["userTurns"] += 1
            content = d.get("content") or ""
            tags = {k: v for k, v in TAG.findall(content)}
            req = tags.get("USER_REQUEST", "" if "USER_REQUEST" in content else content).strip()
            if not settings_model and "USER_SETTINGS_CHANGE" in tags:
                settings_model = model_from_settings(tags["USER_SETTINGS_CHANGE"])
            if not r["title"] and req:
                r["title"] = req.splitlines()[0][:120]
        elif t == "PLANNER_RESPONSE":
            flush_cancelled()
            if st == "ERROR":
                r["errors"] += 1
            if any(k in d for k in ("input_tokens", "output_tokens", "cache_read_tokens")):
                r["tokens"]["input"] += d.get("input_tokens", 0) or 0
                r["tokens"]["output"] += d.get("output_tokens", 0) or 0
                r["tokens"]["cacheRead"] += d.get("cache_read_tokens", 0) or 0
                r["modelsByCall"].append(normalize_model(d.get("model")) or settings_model or "agy-unknown")
            for c in d.get("tool_calls") or []:
                r["toolCalls"] += 1
                queue.append(c)
                if c.get("name") in ("edit_file", "write_file", "replace_file_content", "multi_replace_file_content"):
                    p = (c.get("args") or {}).get("Path") or (c.get("args") or {}).get("TargetFile")
                    if p and p not in r["fileEdits"]:
                        r["fileEdits"].append(p)
        elif t == "GENERIC":
            if queue:
                queue.pop(0); r["pairedResults"] += 1
            if st == "ERROR":
                r["errors"] += 1
        elif t == "ERROR_MESSAGE":
            r["errors"] += 1
        elif t == "SYSTEM_MESSAGE":
            r["systemMessages"] += 1
    if live:
        r["inFlightCalls"] += len(queue)
    else:
        r["cancelledCalls"] += len(queue)
    return r


def index_rows(db, ids):
    c = sqlite3.connect(f"file:{db}?mode=ro", uri=True)
    ddl = c.execute("select sql from sqlite_master where name='conversation_summaries'").fetchone()[0]
    cols = [x[1] for x in c.execute("pragma table_info(conversation_summaries)")]
    rows = [dict(zip(cols, r)) for r in c.execute("select * from conversation_summaries") if r[0] in ids]
    c.close()
    return ddl, cols, rows


def write_index(path, ddl, cols, rows):
    if os.path.exists(path):
        os.remove(path)
    c = sqlite3.connect(path)
    c.execute("pragma journal_mode=wal")
    c.execute(ddl)
    for r in rows:
        r = dict(r)
        for k in ("workspace_uris", "preview", "title"):
            if isinstance(r.get(k), str):
                r[k] = anon(r[k])
        r["raw_summary"] = None  # protobuf; not read by coSlash
        c.execute(f"insert into conversation_summaries ({','.join(cols)}) values ({','.join('?' * len(cols))})", [r[k] for k in cols])
    c.commit()
    c.execute("pragma wal_checkpoint(TRUNCATE)")
    c.close()
    for side in ("-wal", "-shm"):
        if os.path.exists(path + side):
            os.remove(path + side)


def expected_for(row, lines, version, synthetic=False):
    p = parse(lines)
    return dict(id=row["conversation_id"], parentId=row.get("parent_conversation_id") or "", agentName=row.get("agent_name") or "",
                battleId=row.get("battle_id") or "", winnerId=row.get("winning_conversation_id") or "",
                workspaceURIs=json.loads(anon(row.get("workspace_uris") or "[]")),
                placeholder=str(row.get("last_modified_time", "")).startswith("0001-01-01"),
                hasTranscript=bool(lines) or lines == [], **p)


def resolve_gen(sources, key):
    nd = os.path.join(sources, "gen", key[1:] + ".ndjson")
    for l in open(nd):
        d = json.loads(l)
        if d.get("event") == "init":
            return d["conversation_id"]
    raise SystemExit(f"no init event in {nd}")


def build(sources, out):
    for scen, (version, store, ids) in SCENARIOS.items():
        sroot = os.path.join(sources, store)
        if store == "gen":
            ids = [resolve_gen(sources, i) for i in ids]
            sroot = os.path.join(sources, "gen", "store")
        home = os.path.join(out, scen, "home", ".gemini", "antigravity-cli")
        shutil.rmtree(os.path.join(out, scen), ignore_errors=True)
        os.makedirs(home)
        ddl, cols, rows = index_rows(os.path.join(sroot, "conversation_summaries.db"), ids)
        if len(rows) != len(ids):
            raise SystemExit(f"{scen}: index rows {len(rows)} != {len(ids)}")
        write_index(os.path.join(home, "conversation_summaries.db"), ddl, cols, rows)
        convs = []
        for row in rows:
            src = os.path.join(sroot, "brain", row["conversation_id"], LOGS)
            dst = os.path.join(home, "brain", row["conversation_id"], LOGS)
            os.makedirs(os.path.dirname(dst))
            text = anon(open(src).read())
            if scen == "v1520-long":
                text = trim_long(text)
            open(dst, "w").write(text)
            convs.append(expected_for(row, [json.loads(l) for l in text.splitlines() if l.strip()], version))
        json.dump(dict(scenario=scen, agyVersion=version, synthetic=False, conversations=convs),
                  open(os.path.join(out, scen, "expected.json"), "w"), indent=1)
    build_synthetic(out)


def trim_long(text, limit=300 * 1024):
    out, size = [], 0
    for l in text.splitlines(keepends=True):
        if size + len(l) > limit:
            break
        out.append(l); size += len(l)
    return "".join(out)


def synthetic_store(out, scen, rows, transcripts, note):
    home = os.path.join(out, scen, "home", ".gemini", "antigravity-cli")
    shutil.rmtree(os.path.join(out, scen), ignore_errors=True)
    os.makedirs(home)
    ddl = SYN_DDL
    cols = [c.split()[0].strip("`") for c in re.findall(r"`[a-z_]+` [a-z]+", ddl)]
    full = []
    for r in rows:
        base = dict(title="", preview="", step_count=0, last_modified_time="2026-12-01 00:00:00+00:00", workspace_uris='["file:///home/dev/repo"]',
                    status="CASCADE_RUN_STATUS_IDLE", source="", project_id="default-cli-project", agent_name="", parent_conversation_id="",
                    nesting_depth=0, battle_id="", winning_conversation_id="", not_fully_idle=0, killed=0,
                    last_user_input_time="2026-12-01 00:00:00+00:00", last_user_input_step_index=-1, app_data_dir="antigravity-cli",
                    raw_summary=None, group_id="")
        base.update(r)
        full.append(base)
    write_index(os.path.join(home, "conversation_summaries.db"), ddl, cols, full)
    convs = []
    for row in full:
        lines = transcripts.get(row["conversation_id"], [])
        dst = os.path.join(home, "brain", row["conversation_id"], LOGS)
        os.makedirs(os.path.dirname(dst))
        open(dst, "w").write("".join(json.dumps(x) + "\n" for x in lines))
        convs.append(expected_for(row, lines, "1.5.20"))
    json.dump(dict(scenario=scen, agyVersion="1.5.20", synthetic=True, note=note, conversations=convs),
              open(os.path.join(out, scen, "expected.json"), "w"), indent=1)


SYN_DDL = ("CREATE TABLE `conversation_summaries` (`conversation_id` text,`title` text NOT NULL DEFAULT \"\",`preview` text NOT NULL DEFAULT \"\","
           "`step_count` integer NOT NULL DEFAULT 0,`last_modified_time` datetime NOT NULL,`workspace_uris` text NOT NULL,`status` text NOT NULL DEFAULT \"\","
           "`source` text NOT NULL DEFAULT \"\",`project_id` text NOT NULL DEFAULT \"\",`agent_name` text NOT NULL DEFAULT \"\","
           "`parent_conversation_id` text NOT NULL DEFAULT \"\",`nesting_depth` integer NOT NULL DEFAULT 0,`battle_id` text NOT NULL DEFAULT \"\","
           "`winning_conversation_id` text NOT NULL DEFAULT \"\",`not_fully_idle` numeric NOT NULL DEFAULT false,`killed` numeric NOT NULL DEFAULT false,"
           "`last_user_input_time` datetime NOT NULL,`last_user_input_step_index` integer NOT NULL DEFAULT -1,`app_data_dir` text NOT NULL DEFAULT \"\","
           "`raw_summary` blob,`group_id` text NOT NULL DEFAULT \"\",PRIMARY KEY (`conversation_id`))")


def ui(text, ts="2026-12-01T00:00:00Z"):
    return dict(step_index=0, source="USER_EXPLICIT", type="USER_INPUT", status="DONE", created_at=ts,
                content=f"<USER_REQUEST>\n{text}\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: {ts}.\n</ADDITIONAL_METADATA>")


def pr(i, model="gemini-4-carbon-medium", tools=None, content=None, status="DONE", error=None, inp=1000, out=100, cache=0):
    d = dict(step_index=i, source="MODEL", type="PLANNER_RESPONSE", status=status, created_at="2026-12-01T00:00:01Z", model=model,
             thinking="synthetic thinking text that must never be stored", input_tokens=inp, cache_read_tokens=cache, output_tokens=out)
    if tools: d["tool_calls"] = tools
    if content: d["content"] = content
    if error: d["error"] = error
    return d


def gen(i, content, status="DONE"):
    return dict(step_index=i, source="MODEL", type="GENERIC", status=status, created_at="2026-12-01T00:00:02Z",
                content=f"Created At: 2026-12-01T00:00:02Z\nCompleted At: 2026-12-01T00:00:02Z\n{content}")


def build_synthetic(out):
    a, b, c = "5ca1ab1e-0000-4000-8000-000000000001", "5ca1ab1e-0000-4000-8000-000000000002", "5ca1ab1e-0000-4000-8000-000000000003"
    synthetic_store(out, "synthetic-error-message", [dict(conversation_id=a, step_count=5)], {a: [
        ui("Rename the helper"), pr(1, tools=[dict(name="read_file", args=dict(Path="/home/dev/repo/a.py"))]),
        gen(2, "1: def helper(): pass"), pr(3, status="ERROR", error="model stream ended unexpectedly", inp=500, out=0),
        dict(step_index=4, source="SYSTEM", type="ERROR_MESSAGE", status="DONE", created_at="2026-12-01T00:00:03Z", content="stream reading error: unexpected EOF")]},
        "hand-built from observed 1.5.20 shapes: PLANNER_RESPONSE ERROR with error field, ERROR_MESSAGE")
    synthetic_store(out, "synthetic-battle", [dict(conversation_id=b, battle_id="battle-1", winning_conversation_id=c, step_count=2),
                                              dict(conversation_id=c, battle_id="battle-1", winning_conversation_id=c, step_count=2,
                                                   last_modified_time="2026-12-01 00:00:05+00:00")],
                    {b: [ui("Write hello"), pr(1, content="Candidate A")], c: [ui("Write hello"), pr(1, content="Candidate B")]},
                    "hand-built: no real battle-mode data exists (R-01)")
    d = "5ca1ab1e-0000-4000-8000-000000000005"
    synthetic_store(out, "synthetic-background-task", [dict(conversation_id=d, step_count=4)], {d: [
        ui("Start the test suite in the background and summarize"),
        pr(1, tools=[dict(name="run_command", args=dict(CommandLine="go test ./...", WaitMsBeforeAsync=500))]),
        gen(2, "Background task started (task id 7f3a)", status="RUNNING"),
        pr(3, content="Tests are running in the background.")]},
        "hand-built from observed 1.5.20 shape: GENERIC status RUNNING for a background task (118 seen in real data)")
    synthetic_store(out, "synthetic-placeholder-complete",
                    [dict(conversation_id="5ca1ab1e-0000-4000-8000-000000000004", status="CASCADE_RUN_STATUS_RUNNING", step_count=0,
                          last_modified_time="0001-01-01 00:00:00+00:00", not_fully_idle=1)],
                    {"5ca1ab1e-0000-4000-8000-000000000004": [ui("Add a test"), pr(1, tools=[dict(name="write_file", args=dict(Path="/home/dev/repo/t.py", Content="assert True", Overwrite=False))]),
                                                              gen(2, "Created file"), pr(3, content="Done.")]},
                    "placeholder index row with a complete transcript (observed in real data)")


def check(out):
    bad = 0
    for scen in sorted(os.listdir(out)):
        exp_p = os.path.join(out, scen, "expected.json")
        if not os.path.isfile(exp_p):
            continue
        exp = json.load(open(exp_p))
        for conv in exp["conversations"]:
            tp = os.path.join(out, scen, "home", ".gemini", "antigravity-cli", "brain", conv["id"], LOGS)
            lines = [json.loads(l) for l in open(tp) if l.strip()]
            p = parse(lines)
            for k, v in p.items():
                if conv.get(k) != v:
                    bad += 1; print(f"DRIFT {scen} {conv['id'][:8]} {k}: {conv.get(k)} != {v}")
    for root, _, files in os.walk(out):
        for f in files:
            if f.endswith((".jsonl", ".json")):
                t = open(os.path.join(root, f), errors="replace").read()
                m = PRIVACY.search(t)
                if m:
                    bad += 1; print("PRIVACY", os.path.join(root, f), m.group(0))
            if f.endswith(("-wal", "-shm")) or os.path.islink(os.path.join(root, f)):
                bad += 1; print("SIDECAR/SYMLINK", os.path.join(root, f))
    print("check:", "OK" if not bad else f"{bad} problems")
    return bad


def hashes(out):
    rows = []
    for root, _, files in os.walk(out):
        for f in sorted(files):
            p = os.path.join(root, f)
            if p.endswith((".py", "README.md")):
                continue
            rows.append(f"| `{os.path.relpath(p, out)}` | `{hashlib.sha256(open(p, 'rb').read()).hexdigest()[:16]}` |")
    return "\n".join(sorted(rows))


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("--sources")
    ap.add_argument("--out", required=True)
    ap.add_argument("--check", action="store_true")
    ap.add_argument("--hashes", action="store_true")
    a = ap.parse_args()
    if a.hashes:
        print(hashes(a.out)); sys.exit(0)
    if not a.check:
        build(a.sources, a.out)
    sys.exit(1 if check(a.out) else 0)
