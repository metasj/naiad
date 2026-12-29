//go:build !no_talk

package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestTalkInTongues(t *testing.T) {
	s, do := setup(t)
	ana, kenji, ad, helper := account(t, s, "ana", false), account(t, s, "kenji", false), account(t, s, "ad", true), account(t, s, "helper", false)
	for _, m := range modules {
		if m.Name == "talk" {
			if err := m.Commands["translator"](s, []string{"helper"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	do("PUT", "/w/Plough", ana, "# Plough\nIt turns the soil.\n")
	post := func(path, who string, kv ...string) (int, string) {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		w, _ := do("POST", path, who, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		return w.StatusCode, w.Header.Get("X-Note")
	}
	code := func(what string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s: got %d, want %d", what, got, want)
		}
	}
	waiting := func() (n int) { s.r.QueryRow(`select count(*) from talk_wanted`).Scan(&n); return }
	post("/s/talk/lang", ana, "lang", "es", "title", "Plough")
	post("/s/talk/lang", kenji, "lang", "ja", "title", "Plough")
	c, _ := post("/s/talk/lang", ana, "lang", "xx")
	code("unknown language", c, 400)
	_, id := post("/s/note", ana, "title", "Plough", "text", "El arado es viejo.")
	_, reply := post("/s/note", ana, "title", "Plough", "text", "Muy viejo.", "parent", id)
	_, secret := post("/s/note", ana, "title", "Plough", "text", "Oculto.")
	post("/s/note/"+secret, ad, "do", "hide")

	do("GET", "/w/Plough", kenji, "")
	if waiting() != 0 {
		t.Error("reading the page alone set the translator to work")
	}
	p, _ := s.load("Plough")
	now := "/s/talk?page=" + itoa(p.ID)
	w, b := do("GET", now, kenji, "")
	if n := waiting(); n != 2 || !strings.Contains(b, "翻訳待ち") || strings.Contains(b, "Oculto") {
		t.Error("waiting:", n, b)
	}
	if w, _ = do("GET", now, kenji, "", "If-None-Match", w.Header.Get("ETag")); w.StatusCode != 304 {
		t.Error("nothing is new, yet", w.StatusCode)
	}
	w, _ = do("GET", "/s/talk/wanted", kenji, "")
	code("list for someone who is no helper", w.StatusCode, 403)
	var j struct {
		Note                 int64
		To, From, Text, Page string
	}
	_, b = do("GET", "/s/talk/wanted", helper, "")
	json.Unmarshal([]byte(b), &j)
	if itoa(j.Note) != reply || j.To != "ja" || j.From != "es" || j.Text != "Muy viejo." || j.Page != "Plough" {
		t.Errorf("newest first: %+v", j)
	}
	c, _ = post("/s/talk/"+id, kenji, "lang", "ja", "from", "es", "model", "m", "text", "x")
	code("machine translation from an editor", c, 403)
	c, _ = post("/s/talk/"+id, "", "lang", "ja", "text", "x")
	code("correction without an account", c, 401)
	c, _ = post("/s/talk/"+id, helper, "lang", "ja", "from", "es", "model", "m", "text", "鋤は古い。<script>alert(1)</script>")
	code("translation", c, 204)
	c, _ = post("/s/talk/"+id, helper, "lang", "ja", "from", "es", "model", "m", "text", "again")
	code("translation nobody waits for", c, 409)
	c, _ = post("/s/talk/"+reply, helper, "lang", "ja", "from", "ja", "model", "m")
	code("already in that language", c, 204)
	_, b = do("GET", "/w/Plough", kenji, "")
	if !strings.Contains(b, "鋤は古い。") || !strings.Contains(b, "Españolから機械翻訳") || !strings.Contains(b, "El arado es viejo.") || strings.Contains(b, "<script>alert") || strings.Contains(b, "翻訳待ち") {
		t.Error("page in Japanese:", b)
	}
	if _, b = do("GET", "/w/Plough", ana, ""); strings.Contains(b, "鋤") {
		t.Error("Japanese shown to Ana")
	}
	c, _ = post("/s/talk/"+id, kenji, "lang", "ja", "text", "犂は古い。")
	code("correction", c, 303)
	if _, b = do("GET", now, kenji, ""); !strings.Contains(b, "犂は古い。") || !strings.Contains(b, "kenjiさんが訳を修正") {
		t.Error("corrected:", b)
	}
	if _, b = do("GET", "/s/recent", "", ""); !strings.Contains(b, "translation:") || !strings.Contains(b, "犂") || strings.Contains(b, "鋤") {
		t.Error("recent changes")
	}
	var said string
	s.r.QueryRow(`select max(id) from talk_texts`).Scan(&said)
	c, _ = post("/s/talk/"+id, kenji, "lang", "ja", "do", "hide", "said", said)
	code("hidden by an editor", c, 403)
	post("/s/talk/"+id, ad, "lang", "ja", "do", "hide", "said", said)
	if _, b = do("GET", "/s/talk/"+id+"?lang=ja", kenji, ""); strings.Contains(b, "犂") || !strings.Contains(b, "鋤") {
		t.Error("hidden version is shown")
	}
	if _, b = do("GET", "/w/Plough", kenji, ""); !strings.Contains(b, "鋤") {
		t.Error("the version before a hidden one should come back")
	}
	w, _ = do("GET", "/s/talk/"+secret+"?lang=ja", kenji, "")
	code("hidden comment", w.StatusCode, 404)
	post("/s/accounts/deleted", ad, "title", "Plough", "do", "delete")
	w, _ = do("GET", now, kenji, "")
	code("deleted page", w.StatusCode, 404)
	w, _ = do("GET", "/s/talk/"+id+"?lang=ja", kenji, "")
	code("comment on a deleted page", w.StatusCode, 404)
}

func TestTongues(t *testing.T) {
	for _, x := range tongues {
		if x.Name == "" || x.Waiting == "" || x.Improve == "" || strings.Count(x.From, "%") != 1 || strings.Count(x.Mended, "%") != 1 || len(x.Words) != len(tongues[0].Words) {
			t.Errorf("%s lacks something", x.Code)
		}
	}
}
