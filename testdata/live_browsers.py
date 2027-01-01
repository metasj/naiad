"""Two editors write in one page with the module live: python testdata/live_browsers.py NAIAD [chromium firefox webkit]"""
import os, subprocess, sys, tempfile, time, urllib.request
from playwright.sync_api import sync_playwright

NAIAD = os.path.abspath(sys.argv[1])
TEXT = "---\ntags: farming\n---\nThe **plough** turns the soil.\n\n## Kinds\n\nThere are two kinds.\n\n| Kind | Oxen |\n| --- | --- |\n| Scots | 8 |\n\n## Use\n\nIn spring.\n"
TYPE = """async ([after, text]) => { const v = naiadEditor.view; const i = v.state.doc.toString().indexOf(after); if (i < 0) throw Error("no " + after)
  v.focus(); v.dispatch({selection: {anchor: i + after.length}}) }"""
text = lambda p: p.evaluate("() => naiadEditor.view.state.doc.toString()")


def until(what, f):
    for _ in range(80):
        if f():
            return
        time.sleep(0.1)
    raise AssertionError(what)


def write(p, after, words):
    p.evaluate(TYPE, [after, words])
    p.keyboard.type(words, delay=10)


def check(browser, base, pw, shots):
    pages, errors = {}, []
    for name in ("Ann", "Bo"):
        p = browser.new_context(viewport={"width": 800 if name == "Ann" else 390, "height": 760}, device_scale_factor=2).new_page()
        p.set_default_timeout(8000)
        p.on("pageerror", lambda e: errors.append(str(e)))
        p.on("dialog", lambda d: (errors.append(d.message) if d.type == "alert" else None, d.accept()))
        p.goto(base + "/s/login")
        p.fill("[name=name]", name)
        p.fill("[type=password]", pw[name])
        p.press("[type=password]", "Enter")
        p.wait_for_url(lambda u: "login" not in u)
        pages[name] = p
    ann, bo = pages["Ann"], pages["Bo"]
    raw = lambda: ann.request.get(base + "/w/Plough?raw").text()
    ann.request.put(base + "/w/Plough", data=TEXT, headers={"If-Match": ann.request.get(base + "/w/Plough?raw").headers["etag"]})
    ann.goto(base + "/w/Plough?edit")
    ann.click("#tb [data-do=live]")
    ann.click("text=Start live session")
    ann.wait_for_selector(".live-banner")
    bo.goto(base + "/w/Plough")
    bo.click("text=Join live")
    bo.wait_for_selector(".live-banner .live-chip")
    until("both have one text", lambda: text(ann) == text(bo))
    write(ann, "turns the soil.", " A team pulls it.")
    write(bo, "two kinds.", " One is heavy.")
    until("two places", lambda: text(ann) == text(bo) and "A team pulls it." in text(bo) and "One is heavy." in text(ann))
    if shots:
        time.sleep(0.6)
        ann.screenshot(path=shots + "/ann.png"), bo.screenshot(path=shots + "/bo.png")
    for p, k in ((ann, 1), (bo, 2)):
        p.evaluate("""k => { const v = naiadEditor.view; let i = 0; const f = () => { const n = v.state.doc.length, a = Math.floor(Math.random() * n)
          v.dispatch({changes: Math.random() < .4 ? {from: a, to: Math.min(n, a + 3)} : {from: a, insert: "abc\\n"[i % 4] + k}}); if (++i < 80) setTimeout(f, Math.random() * 15); else window.done = true }; f() }""", k)
    until("160 random edits", lambda: ann.evaluate("window.done") and bo.evaluate("window.done") and text(ann) == text(bo))
    # A connection that breaks: both go on writing, and both texts meet again.
    bo.context.set_offline(True)
    write(bo, "", "Offline. ")
    write(ann, "", "Online. ")
    time.sleep(1)
    bo.context.set_offline(False)
    until("the two meet after a break", lambda: text(ann) == text(bo) and "Offline." in text(ann) and "Online." in text(bo))
    ann.evaluate("() => { const v = naiadEditor.view; v.dispatch({changes: {from: 0, to: v.state.doc.length, insert: '---\\ntags: farming\\n---\\nThe plough.\\n\\n## Use\\n\\nIn spring.\\n'}}) }")
    until("a new text", lambda: text(ann) == text(bo))
    bo.click("text=Save this version")
    until("a version is saved", lambda: "The plough." in raw() and "tags: farming" in raw())
    write(ann, "In spring.", " And autumn.")
    until("writing goes on", lambda: text(ann) == text(bo) and "autumn" in text(bo))
    ann.click("text=End & save")
    until("the end is saved", lambda: "And autumn." in raw())
    ann.wait_for_url(lambda u: "edit" not in u)
    bo.wait_for_selector(".live-banner", state="detached")
    assert raw().count("## Use") == 1, raw()
    # One section: the rest of the page stays as it is.
    ann.goto(base + "/w/Plough?edit")
    ann.click("#tb [data-do=live]")
    ann.get_by_label("Shared zone").select_option(label="§ Use")
    ann.click("text=Start live session")
    ann.wait_for_selector(".live-banner .live-chip")
    bo.goto(base + "/w/Plough")
    bo.click("text=Join live")
    bo.wait_for_selector(".live-banner .live-chip")
    until("only the section opens", lambda: text(bo) == text(ann) and text(bo).startswith("## Use"))
    write(bo, "And autumn.", " And winter.")
    until("the section is shared", lambda: "winter" in text(ann))
    ann.click("text=End & save")
    until("the section is saved", lambda: "And winter." in raw() and "The plough." in raw() and raw().count("## Use") == 1)
    assert not errors, errors


with tempfile.TemporaryDirectory() as td:
    db, port = td + "/w.db", 18897
    os.mkdir(td + "/in")
    open(td + "/in/Plough.md", "w").write(TEXT)
    run = lambda *a: subprocess.run([NAIAD, "-db", db, *a], check=True, capture_output=True, text=True).stdout.split("\n")
    run("import", td + "/in")
    pw = {n: [l for l in run("user", n) if l][-1].split()[-1] for n in ("Ann", "Bo")}
    server = subprocess.Popen([NAIAD, "-db", db, "-addr", f"127.0.0.1:{port}", "serve"])
    try:
        for _ in range(50):
            try:
                urllib.request.urlopen(f"http://127.0.0.1:{port}/s/login", timeout=1)
                break
            except OSError:
                time.sleep(0.1)
        with sync_playwright() as pw_:
            for name in sys.argv[2:] or ("chromium", "firefox", "webkit"):
                b = getattr(pw_, name).launch(executable_path=os.environ.get("BROWSER_PATH") or None)
                check(b, f"http://127.0.0.1:{port}", pw, os.environ.get("SHOTS"))
                print("[ok] live in", name, flush=True)
                b.close()
    finally:
        server.terminate()
