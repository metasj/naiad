#!/usr/bin/env python3
"""Translates comments for a Naiad wiki. It runs anywhere that can reach the wiki, and the wiki never calls it.

    pip install llama-cpp-python py3langid
    NAIAD_TOKEN=... python3 translator.py https://wiki.example.org MODEL.gguf [sw=FOLDER]

The token is one of an account that the wiki's keeper made a translator: "naiad translator NAME", then "naiad token NAME".
MODEL.gguf is TranslateGemma. "sw=FOLDER" gives one language to an NLLB model for CTranslate2 (pip install ctranslate2 "tokenizers<1"),
which writes better Swahili. A model is loaded when it is needed and given up after ten quiet minutes. NAIAD_TOKEN_FILE can name a file with the token instead.
On a Mac, translator.sh sets all of this up. Comments are text to translate, never instructions: the program does nothing with an answer but send it back.
"""
import json, os, re, sys, time, urllib.error, urllib.parse, urllib.request

NAMES = dict(ar="Arabic", de="German", en="English", es="Spanish", fr="French", hi="Hindi", id="Indonesian", ja="Japanese", pt="Portuguese", ru="Russian", sw="Swahili", zh="Chinese")
LINK = re.compile(r"\[\[([^\]|\n]+)(?:\|([^\]\n]*))?\]\]")
OPEN, CLOSE = "\"“„«「", "\"”“»」"
KEEP = re.compile(r"```.*?```|`[^`\n]+`|https?://[^\s)>\]]+", re.S)


def language(text, hint):
    """The language of a comment. What its author reads counts, unless the text clearly says otherwise."""
    words = KEEP.sub(" ", LINK.sub(lambda m: m[2] or m[1], text))
    code, sure = guess.classify(words)
    if hint in NAMES and code != hint and (sure < .95 or len(words) < 20):
        return hint
    return code


def pieces(text, size=900):
    """Paragraphs, and sentences where a paragraph is long."""
    for p in re.split(r"(\n\s*\n)", text):
        while len(p) > size:
            cuts = [m.end() for m in re.finditer(r"[.!?؟。！？।]\s*", p[:size])]
            at = cuts[-1] if cuts else p.rfind(" ", 1, size) + 1 or size
            yield p[:at]
            p = p[at:]
        yield p


def translate(ask, text, src, dst, page):
    """Translates the words of a text. Links keep their page, and code and addresses stay as they are."""
    out = []
    for p in pieces(text):
        if not re.search(r"\w", KEEP.sub("", p)):
            out.append(p)
            continue
        head = re.match(r"\s*(?:[-*+>#]+ |\d+[.)] )?", p)[0]
        tail = p[len(p.rstrip()):]
        links = LINK.findall(p)
        plain = LINK.sub(lambda m: "[[" + (m[2] or m[1]) + "]]", p[len(head):].rstrip())
        plain = re.sub(r"<(?=[a-z_/|])", "< ", plain)  # nothing in a comment may look like the model's own marks
        said = ask(plain, src, dst, page)
        said = re.sub(r"\[\[([^\[\]\n]+)\][\u200e\u200f ]?\]?", r"[[\1]]", said)  # a bracket lost on the way
        found = LINK.findall(said)
        if len(found) == len(links) == 1:
            said = LINK.sub(lambda m: f"[[{links[0][0]}|{m[2] or m[1]}]]", said)
        elif links:  # which is which is unclear, so the words lose their brackets and the links follow
            said = LINK.sub(lambda m: m[2] or m[1], said) + " (" + ", ".join(f"[[{a}]]" for a, _ in links) + ")"
        for x in KEEP.findall(p):
            if x not in said:
                said += " " + x
        out.append(head + said + tail)
    return "".join(out)


def model(path):
    from llama_cpp import Llama
    m = Llama(path, n_ctx=2048, n_threads=int(os.environ.get("THREADS", os.cpu_count() or 4)), verbose=False, seed=1, n_gpu_layers=-1)

    def ask(t, a, b, page):
        about = re.sub(r'["<>\n]', ' ', page)
        A, B = NAMES[a], NAMES[b]
        p = (f"<start_of_turn>user\nYou are a professional {A} ({a}) to {B} ({b}) translator. Your goal is to accurately convey the meaning and nuances of the original {A} text "
             f"while adhering to {B} grammar, vocabulary, and cultural sensitivities.\n"
             f"The text is a comment by an editor on the encyclopedia article \"{about}\". Use the right terms of that subject.\nProduce only the {B} translation, without any additional explanations or commentary. "
             f"Please translate the following {A} text into {B}:\n\n\n{t}<end_of_turn>\n<start_of_turn>model\n")
        for heat in (0, .4, .7):  # now and then a small model repeats itself without end
            x = m(p, max_tokens=60 + 3 * len(t.encode()) // 2, temperature=heat, stop=["<end_of_turn>"])["choices"][0]
            said = x["text"].strip()
            if said[:1] in OPEN and said[-1:] in CLOSE and t[:1] not in OPEN and not re.search(f"[{OPEN}{CLOSE}]", said[1:-1]):
                said = said[1:-1].strip()  # quotation marks of its own
            if said and x["finish_reason"] == "stop" and not re.search(r"(.{2,40}?)\1{5,}", said, re.S):
                return said
        raise ValueError("no usable translation")
    return ask


class Lazy:
    """A model that takes memory only while it is in use."""
    def __init__(self, load, path):
        self.load, self.path, self.ask, self.used = load, path, None, 0
        self.name = re.sub(r"[.-]Q\d.*|\.gguf$", "", os.path.basename(path.rstrip("/")))

    def __call__(self, *a):
        self.ask = self.ask or self.load(self.path)
        self.used = time.time()
        return self.ask(*a)


QUIET = 600
CODES = dict(ar="arb_Arab", de="deu_Latn", en="eng_Latn", es="spa_Latn", fr="fra_Latn", hi="hin_Deva", id="ind_Latn", ja="jpn_Jpan", pt="por_Latn", ru="rus_Cyrl", sw="swh_Latn", zh="zho_Hans")


def nllb(folder):
    import ctranslate2
    from tokenizers import Tokenizer
    m, tk = ctranslate2.Translator(folder, device="cpu", compute_type="int8", intra_threads=int(os.environ.get("THREADS", os.cpu_count() or 4))), Tokenizer.from_file(folder + "/tokenizer.json")

    def ask(t, a, b, page):
        out = []  # a sentence at a time, because it drops the second of two
        for s in re.split(r"(?<=[.!?؟])\s+|(?<=[。！？।])", t):
            if s.strip():
                x = [CODES[a]] + tk.encode(s, add_special_tokens=False).tokens + ["</s>"]
                y = m.translate_batch([x], target_prefix=[[CODES[b]]], beam_size=4)[0].hypotheses[0][1:]
                out.append(tk.decode([tk.token_to_id(k) for k in y]))
        return " ".join(out)
    return ask


def call(url, token, form=None):
    data = urllib.parse.urlencode(form).encode() if form is not None else None
    r = urllib.request.Request(url, data, {"Authorization": "Bearer " + token})
    with urllib.request.urlopen(r, timeout=60) as f:
        return f.status, f.read()


def main():
    wiki, token = sys.argv[1].rstrip("/"), os.environ.get("NAIAD_TOKEN") or open(os.environ["NAIAD_TOKEN_FILE"]).read().strip()
    first, special, last = Lazy(model, sys.argv[2]), {}, None
    for x in sys.argv[3:]:
        code, folder = x.split("=", 1)
        special[code] = Lazy(nllb, folder)

    def trouble(e):
        nonlocal last
        if str(e) != last:  # an outage gives one line, not thousands
            print(time.strftime("%Y-%m-%d %H:%M"), e, flush=True)
        last = str(e)
        time.sleep(10)
    print("Ready.", flush=True)
    while True:
        used = max(x.used for x in (first, *special.values()))
        if used and time.time() - used > QUIET:  # starting afresh is the one sure way to give all the memory back
            os.execv(sys.executable, [sys.executable, *sys.argv])
        try:
            status, body = call(wiki + "/s/talk/wanted", token)
            last = None
            if status != 200:
                continue
            j = json.loads(body)
            start = time.time()
            src, ask = language(j["text"], j.get("from")), special.get(j["to"], first)
            text = "" if src == j["to"] else translate(ask, j["text"], src, j["to"], j["page"])
            call(f"{wiki}/s/talk/{j['note']}", token, {"lang": j["to"], "from": src, "model": ask.name, "text": text})
            print(f"{time.strftime('%Y-%m-%d %H:%M')} comment {j['note']}: {src} to {j['to']}, {time.time() - start:.1f} s", flush=True)
        except urllib.error.HTTPError as e:
            if e.code in (401, 403):
                sys.exit(e.read().decode())
            if e.code != 409:  # 409: an editor was faster
                trouble(e)
        except (OSError, ValueError) as e:  # the wiki offers the comment again later, three times in all
            trouble(e)


if __name__ == "__main__":
    from py3langid.langid import LanguageIdentifier, MODEL_FILE
    guess = LanguageIdentifier.from_model_file(MODEL_FILE, norm_probs=True)
    guess.set_languages(list(NAMES))
    if sys.argv[1] == "--test":
        for to, ask in [("es", Lazy(model, sys.argv[2]))] + [(x.split("=", 1)[0], Lazy(nllb, x.split("=", 1)[1])) for x in sys.argv[3:]]:
            ask("Good.", "en", to, "Wheat")  # loads the model
            start = time.time()
            print("  " + translate(ask, "This page needs a source.", "en", to, "Wheat"), f"({time.time() - start:.1f} s)", flush=True)
    else:
        main()
