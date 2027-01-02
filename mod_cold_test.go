//go:build !no_cold

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestColdPacks(t *testing.T, n int, shards int) (string, *coldManifest) {
	t.Helper()
	dir := t.TempDir()
	inPath := filepath.Join(dir, "entries.jsonl")
	var sb strings.Builder
	for i := range n {
		title := fmt.Sprintf("Work/W%07d", i)
		text := fmt.Sprintf("---\nid: np%07d\ntags: [scholarly-work, physics, open-access]\n---\n> [!infobox] Study %d\n> Type: [[t:scholarly-work|Scholarly work]]\n> Author: [[Author %d]]\n> Original source: [@openalex, W%07d]\n> Reference: [@iascholar, fc%07d]\n\nStudy %d investigates [[Work/W%07d]] and [[Missing Target %d]].\n",
			i, i, i%50, i, i, i, (i+1)%n, i)
		line, _ := json.Marshal(coldEntry{Title: title, Text: text})
		sb.Write(line)
		sb.WriteByte('\n')
	}
	if err := os.WriteFile(inPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(dir, "packs")
	m, err := buildColdPacks(coldBuildOpts{
		Input: inPath, OutDir: outDir, Name: "test-ga",
		NumShards: shards, BlockSize: 64, DictBytes: 16384, Workers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	return outDir, m
}

func TestColdBuildServeCopyOnWriteAndTombstone(t *testing.T) {
	outDir, m := buildTestColdPacks(t, 600, 8)
	if m.TotalEntries != 600 || m.NumShards != 8 {
		t.Fatalf("manifest mismatch: entries=%d shards=%d", m.TotalEntries, m.NumShards)
	}
	if m.TotalPackBytes >= m.TotalRawBytes/2 {
		t.Fatalf("expected >=2x compression on structured stubs: raw=%d pack=%d", m.TotalRawBytes, m.TotalPackBytes)
	}

	s, do := setup(t)
	pool, err := openColdPool(outDir, 8)
	if err != nil {
		t.Fatal(err)
	}
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })

	// 1. Cold HTML view renders infobox, blue link to another cold entry, and redlink to missing entry.
	w, body := do("GET", "/w/Work/W0000010", "", "")
	if w.StatusCode != http.StatusOK {
		t.Fatalf("cold view status=%d body=%s", w.StatusCode, body)
	}
	if w.Header.Get("X-Naiad-Tier") != "cold" {
		t.Fatalf("expected X-Naiad-Tier=cold, got %q", w.Header.Get("X-Naiad-Tier"))
	}
	if !strings.Contains(body, "Cold-tier entry") || !strings.Contains(body, "Study 10 investigates") {
		t.Fatalf("cold HTML body missing expected content: %s", body[:min(len(body), 400)])
	}
	// Link to Work/W0000011 exists in cold packs -> must NOT have class="new"
	if strings.Contains(body, `class="new" href="/w/Work/W0000011"`) || strings.Contains(body, `href="/w/Work/W0000011" class="new"`) {
		t.Fatalf("cold target Work/W0000011 rendered as redlink")
	}
	// Link to Missing Target 10 does not exist -> MUST be redlink
	if !strings.Contains(body, `class="new"`) {
		t.Fatalf("expected redlink for missing target")
	}

	// 2. ?raw returns raw markdown with ETag "0" + Cache-Control, supports 304 Not Modified, and ?brief returns 4-line summary.
	w, raw := do("GET", "/w/Work/W0000010?raw", "", "")
	if w.StatusCode != http.StatusOK || w.Header.Get("ETag") != `"0"` || !strings.Contains(w.Header.Get("Cache-Control"), "public") || !strings.Contains(raw, "id: np0000010") {
		t.Fatalf("cold ?raw failed: code=%d etag=%q cc=%q", w.StatusCode, w.Header.Get("ETag"), w.Header.Get("Cache-Control"))
	}
	w, body304 := do("GET", "/w/Work/W0000010?raw", "", "", "If-None-Match", `"0"`)
	if w.StatusCode != http.StatusNotModified || body304 != "" {
		t.Fatalf("cold ?raw If-None-Match failed: code=%d len=%d", w.StatusCode, len(body304))
	}
	w, briefOut := do("GET", "/w/Work/W0000010?brief", "", "")
	if w.StatusCode != http.StatusOK || !strings.HasPrefix(briefOut, "Work/W0000010\n") || !strings.Contains(w.Header.Get("Cache-Control"), "public") {
		t.Fatalf("cold ?brief failed: code=%d body=%q", w.StatusCode, briefOut)
	}
	w, lookupCold := do("GET", "/s/cold/lookup?title=Work/W0000011", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(lookupCold, `"tier":"cold"`) || !strings.Contains(w.Header.Get("Cache-Control"), "public") {
		t.Fatalf("cold /s/cold/lookup failed: code=%d cc=%q body=%s", w.StatusCode, w.Header.Get("Cache-Control"), lookupCold)
	}

	// 3. Case-insensitive title redirects cleanly to canonical cold title.
	w, _ = do("GET", "/w/work/w0000010", "", "")
	if w.StatusCode != http.StatusFound || w.Header.Get("Location") != "/w/Work/W0000010" {
		t.Fatalf("case-insensitive cold redirect failed: code=%d loc=%q", w.StatusCode, w.Header.Get("Location"))
	}

	// 4. Copy-on-Write promotion via ?edit & PUT with If-Match: "0".
	ed := account(t, s, "alice", true)
	w, editBody := do("GET", "/w/Work/W0000010?edit", ed, "")
	if w.StatusCode != http.StatusOK || !strings.Contains(editBody, "Study 10 investigates") {
		t.Fatalf("cold ?edit preload failed: code=%d", w.StatusCode)
	}
	w, _ = do("PUT", "/w/Work/W0000010", ed, "Promoted live revision of Study 10.", "If-Match", `"0"`)
	if w.StatusCode != http.StatusNoContent {
		t.Fatalf("copy-on-write PUT failed: code=%d", w.StatusCode)
	}
	// Now served from Hot SQLite (not cold).
	w, hotBody := do("GET", "/w/Work/W0000010", "", "")
	if w.StatusCode != http.StatusOK || w.Header.Get("X-Naiad-Tier") != "" || !strings.Contains(hotBody, "Promoted live revision") {
		t.Fatalf("promoted page not served from hot SQLite: code=%d tier=%q", w.StatusCode, w.Header.Get("X-Naiad-Tier"))
	}
	// Concurrent second agent trying to promote with stale If-Match: "0" receives 409 Conflict.
	w, _ = do("PUT", "/w/Work/W0000010", ed, "Stale overwrite attempt.", "If-Match", `"0"`)
	if w.StatusCode != http.StatusConflict {
		t.Fatalf("stale cold promotion should return 409, got %d", w.StatusCode)
	}

	// 5. Moderator deletion in Hot SQLite tombstones the cold entry everywhere (view, ?raw, lookup, Exist).
	p, err := s.find("Work/W0000010")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setDeleted(p, true); err != nil {
		t.Fatal(err)
	}
	w, _ = do("GET", "/w/Work/W0000010?raw", "", "")
	if w.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted promoted cold page leaked on ?raw: code=%d", w.StatusCode)
	}
	w, lookupBody := do("GET", "/s/cold/lookup?title=Work/W0000010", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(lookupBody, `"found":false`) {
		t.Fatalf("deleted promoted cold page leaked on /s/cold/lookup: %s", lookupBody)
	}
	have, err := s.exist([]string{fold("Work/W0000010"), fold("Work/W0000011")})
	if err != nil {
		t.Fatal(err)
	}
	if have[fold("Work/W0000010")] || !have[fold("Work/W0000011")] {
		t.Fatalf("exist tombstone mismatch: have=%v", have)
	}

	// 6. Telemetry routes /s/cold and /s/cold/stats work.
	w, statsBody := do("GET", "/s/cold/stats", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(statsBody, `"total_entries":600`) {
		t.Fatalf("/s/cold/stats unexpected: code=%d body=%s", w.StatusCode, statsBody)
	}
	w, pageBody := do("GET", "/s/cold", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(pageBody, "test-ga") {
		t.Fatalf("/s/cold HTML unexpected: code=%d", w.StatusCode)
	}
}

func TestColdHTTPRangeBucketAndConcurrency(t *testing.T) {
	outDir, m := buildTestColdPacks(t, 1200, 8)
	// Serve pack directory over HTTP with native Range support (simulating Cloudflare R2 / S3 / HF).
	ts := httptest.NewServer(http.FileServer(http.Dir(outDir)))
	defer ts.Close()

	pool, err := openColdPool(ts.URL, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// Point lookup over HTTP Range transfers only header+dict+coarse+leaf+block (far smaller than total pack bytes).
	e, _, ok, err := pool.Get("Work/W0000512")
	if err != nil || !ok || e.Title != "Work/W0000512" || !strings.Contains(e.Text, "Study 512 investigates") {
		t.Fatalf("HTTP Range lookup failed: ok=%v err=%v title=%q", ok, err, e.Title)
	}
	reqsAfterFirst := pool.httpReqs.Load()
	bytesAfterFirst := pool.httpBytes.Load()
	if reqsAfterFirst == 0 || bytesAfterFirst <= 0 {
		t.Fatalf("expected HTTP range requests, got reqs=%d bytes=%d", reqsAfterFirst, bytesAfterFirst)
	}
	if uint64(bytesAfterFirst) >= m.TotalPackBytes {
		t.Fatalf("HTTP range read transferred too many bytes (%d >= total pack %d)", bytesAfterFirst, m.TotalPackBytes)
	}

	// Second lookup of same entry hits LRU cache with 0 extra HTTP requests.
	e2, _, ok, err := pool.Get("Work/W0000512")
	if err != nil || !ok || e2.Text != e.Text {
		t.Fatalf("cached lookup failed")
	}
	if pool.httpReqs.Load() != reqsAfterFirst {
		t.Fatalf("expected 0 extra HTTP requests on cached lookup, got +%d", pool.httpReqs.Load()-reqsAfterFirst)
	}

	// Concurrent reads across 16 goroutines under -race.
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 80 {
				idx := (id*73 + i*17) % 1200
				want := fmt.Sprintf("Work/W%07d", idx)
				got, _, ok, err := pool.Get(want)
				if err != nil || !ok || got.Title != want {
					t.Errorf("concurrent Get(%s) failed: ok=%v err=%v got=%q", want, ok, err, got.Title)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestColdBuildFromMarkdownDirAndMerge(t *testing.T) {
	dir := t.TempDir()
	mdDir := filepath.Join(dir, "vault")
	os.MkdirAll(filepath.Join(mdDir, "d", "source"), 0o755)
	os.WriteFile(filepath.Join(mdDir, "index.md"), []byte("# Home\n\nWelcome to [[d:source/wd]].\n"), 0o644)
	os.WriteFile(filepath.Join(mdDir, "d", "source", "wd.md"), []byte("# Wikidata\n\nCC0 entity spine.\n"), 0o644)

	outDir := filepath.Join(dir, "packs")
	m, err := buildColdPacks(coldBuildOpts{Input: mdDir, OutDir: outDir, Name: "vault-cold", NumShards: 4, BlockSize: 16, DictBytes: 0})
	if err != nil || m.TotalEntries != 2 {
		t.Fatalf("md dir build failed: err=%v entries=%d", err, m.TotalEntries)
	}
	pool, err := openColdPool(outDir, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if e, _, ok, err := pool.Get("d:source/wd"); err != nil || !ok || !strings.Contains(e.Text, "CC0 entity spine") {
		t.Fatalf("d:source/wd lookup failed: ok=%v err=%v text=%q", ok, err, e.Text)
	}

	// Test merging two disjoint shard manifests.
	part1, part2, merged := filepath.Join(dir, "p1"), filepath.Join(dir, "p2"), filepath.Join(dir, "merged")
	os.MkdirAll(part1, 0o755)
	os.MkdirAll(part2, 0o755)
	m1 := coldManifest{Version: 1, Name: "p1", NumShards: 4, BlockSize: 64, TotalRawBytes: 1000, Shards: []coldShardInfo{
		{ID: 0, File: "shard-0000.npk", Entries: 10, Size: 300},
		{ID: 1, File: "shard-0001.npk", Entries: 12, Size: 320},
	}}
	m2 := coldManifest{Version: 1, Name: "p2", NumShards: 4, BlockSize: 64, TotalRawBytes: 2000, Shards: []coldShardInfo{
		{ID: 2, File: "shard-0002.npk", Entries: 15, Size: 400},
		{ID: 3, File: "shard-0003.npk", Entries: 20, Size: 500},
	}}
	b1, _ := json.Marshal(m1)
	b2, _ := json.Marshal(m2)
	os.WriteFile(filepath.Join(part1, "manifest.json"), b1, 0o644)
	os.WriteFile(filepath.Join(part2, "manifest.json"), b2, 0o644)
	if err := mergeColdManifests(merged, "combined", []string{part1, part2}); err != nil {
		t.Fatal(err)
	}
	mb, _ := os.ReadFile(filepath.Join(merged, "manifest.json"))
	var got coldManifest
	json.Unmarshal(mb, &got)
	if got.TotalEntries != 57 || got.TotalPackBytes != 1520 || len(got.Shards) != 4 {
		t.Fatalf("merged manifest wrong: %+v", got)
	}
	_ = strconv.Itoa(len(got.Shards))
}

func TestColdStartLifecycleThroughOpen(t *testing.T) {
	outDir, _ := buildTestColdPacks(t, 64, 4)
	oldPath, oldCache := coldPathFlag, coldCacheFlag
	coldPathFlag, coldCacheFlag = outDir, 4
	t.Cleanup(func() { coldPathFlag, coldCacheFlag = oldPath, oldCache })

	st, err := open(filepath.Join(t.TempDir(), "life.db"), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCold(st)
		st.Close()
	})
	pool := getCold(st)
	if pool == nil {
		t.Fatalf("expected open() Module.Start to attach coldPool to returned *Store via s.w")
	}
	if e, _, ok, err := pool.Get("Work/W0000005"); err != nil || !ok || e.Title != "Work/W0000005" {
		t.Fatalf("lifecycle Get failed: ok=%v err=%v", ok, err)
	}
}

func TestColdMultiCollectionPrefixRouting(t *testing.T) {
	dir := t.TempDir()
	// Build two independent collections with DIFFERENT shard counts (3 vs 5) and disjoint prefixes.
	inWork := filepath.Join(dir, "work.jsonl")
	inBook := filepath.Join(dir, "book.jsonl")
	var sw, sb strings.Builder
	for i := range 30 {
		lw, _ := json.Marshal(coldEntry{Title: fmt.Sprintf("Work/W%d", i), Text: fmt.Sprintf("OpenAlex work %d.\n", i)})
		sw.Write(lw)
		sw.WriteByte('\n')
		lb, _ := json.Marshal(coldEntry{Title: fmt.Sprintf("Book/OL%dW", i), Text: fmt.Sprintf("OpenLibrary book %d.\n", i)})
		sb.Write(lb)
		sb.WriteByte('\n')
	}
	os.WriteFile(inWork, []byte(sw.String()), 0o644)
	os.WriteFile(inBook, []byte(sb.String()), 0o644)

	workDir := filepath.Join(dir, "packs", "openalex")
	bookDir := filepath.Join(dir, "packs", "openlibrary")
	if _, err := buildColdPacks(coldBuildOpts{Input: inWork, OutDir: workDir, Name: "openalex", NumShards: 3, BlockSize: 16}); err != nil {
		t.Fatal(err)
	}
	if _, err := buildColdPacks(coldBuildOpts{Input: inBook, OutDir: bookDir, Name: "openlibrary", NumShards: 5, BlockSize: 16}); err != nil {
		t.Fatal(err)
	}

	rootDir := filepath.Join(dir, "packs")
	if err := mergeColdManifests(rootDir, "newpedia-ga", []string{"Work/=" + workDir, "Book/=" + bookDir}); err != nil {
		t.Fatal(err)
	}
	pool, err := openColdPool(rootDir, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	if e, _, ok, err := pool.Get("Work/W17"); err != nil || !ok || !strings.Contains(e.Text, "OpenAlex work 17") {
		t.Fatalf("Work/W17 routing failed: ok=%v err=%v text=%q", ok, err, e.Text)
	}
	if e, _, ok, err := pool.Get("Book/OL22W"); err != nil || !ok || !strings.Contains(e.Text, "OpenLibrary book 22") {
		t.Fatalf("Book/OL22W routing failed: ok=%v err=%v text=%q", ok, err, e.Text)
	}
	if _, _, ok, _ := pool.Get("Place/GN99"); ok {
		t.Fatalf("unexpected hit for unmounted prefix Place/")
	}
}

func TestColdNPK2CompressionLevelsAndValidation(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "items.jsonl")
	var sb strings.Builder
	for i := range 800 {
		line, _ := json.Marshal(coldEntry{
			Title: fmt.Sprintf("Place/GN%06d", i),
			Text:  fmt.Sprintf("---\ntags: [place, geonames]\n---\n> [!infobox] Town %d\n> Country: DE\n> Population: %d\n\nTown %d is a populated place in Germany near [[Place/GN%06d]].\n", i, 1000+i*17, i, (i+1)%800),
		})
		sb.Write(line)
		sb.WriteByte('\n')
	}
	os.WriteFile(inPath, []byte(sb.String()), 0o644)

	// BlockSize > 255 must be rejected for NPK2 (uint8 in-block index).
	if _, err := buildColdPacks(coldBuildOpts{Input: inPath, OutDir: filepath.Join(dir, "bad"), NumShards: 2, BlockSize: 256}); err == nil {
		t.Fatalf("expected error for BlockSize=256")
	}
	if _, err := buildColdPacks(coldBuildOpts{Input: inPath, OutDir: filepath.Join(dir, "badlvl"), NumShards: 2, Level: "ultra"}); err == nil {
		t.Fatalf("expected error for unknown zstd level")
	}

	fastDir := filepath.Join(dir, "fast")
	betterDir := filepath.Join(dir, "better")
	mFast, err := buildColdPacks(coldBuildOpts{Input: inPath, OutDir: fastDir, Name: "fast", NumShards: 2, BlockSize: 128, DictBytes: 16384, Level: "fast"})
	if err != nil {
		t.Fatal(err)
	}
	mBetter, err := buildColdPacks(coldBuildOpts{Input: inPath, OutDir: betterDir, Name: "better", NumShards: 2, BlockSize: 128, DictBytes: 16384, Level: "better"})
	if err != nil {
		t.Fatal(err)
	}
	if mBetter.Version != 2 || mBetter.TotalEntries != 800 {
		t.Fatalf("expected NPK2 with 800 entries, got v=%d entries=%d", mBetter.Version, mBetter.TotalEntries)
	}
	if mBetter.TotalPackBytes > mFast.TotalPackBytes {
		t.Fatalf("expected -level better (%d B) <= -level fast (%d B)", mBetter.TotalPackBytes, mFast.TotalPackBytes)
	}

	pool, err := openColdPool(betterDir, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, idx := range []int{0, 127, 128, 340, 341, 799} {
		want := fmt.Sprintf("Place/GN%06d", idx)
		got, _, ok, err := pool.Get(want)
		if err != nil || !ok || got.Title != want || !strings.Contains(got.Text, fmt.Sprintf("Town %d is a populated place", idx)) {
			t.Fatalf("NPK2 lookup %s failed: ok=%v err=%v got=%q", want, ok, err, got.Title)
		}
	}
}

func TestColdConcordanceViewsEmbedAndProvenance(t *testing.T) {
	dir := t.TempDir()

	// Pack A: cold subwiki articles across Tier-1 (CC0, CC-BY-SA-3.0, CC-BY-SA-4.0), French, and Tier-2 (CC-BY-NC-SA-4.0).
	pagesIn := filepath.Join(dir, "pages.jsonl")
	pageEntries := []coldEntry{
		{Title: "alpinelinux/QEMU", Text: "---\nsource_rev: rev42\nlicense: CC-BY-SA-4.0\n---\n# QEMU\n\nAlpine Linux documents QEMU virtualization and KVM acceleration on lightweight hosts.\n"},
		{Title: "nixos/QEMU", Text: "---\nsource_rev: rev99\nlicense: MIT\n---\n# QEMU\n\nNixOS provides declarative QEMU virtual machine modules and reproducible disk images.\n"},
		{Title: "frwiki/QEMU", Text: "---\nsource_rev: rev7\nlicense: CC-BY-SA-3.0\n---\n# QEMU\n\nQEMU est un logiciel libre de virtualisation et d'emulation materielle.\n"},
		{Title: "ncwiki/QEMU", Text: "---\nsource_rev: rev5\nlicense: CC-BY-NC-SA-4.0\n---\n# QEMU\n\nNon-commercial Tier-2 guide to QEMU that must stay isolated from Tier-1 open views.\n"},
	}
	var sp strings.Builder
	for _, e := range pageEntries {
		b, _ := json.Marshal(e)
		sp.Write(b)
		sp.WriteByte('\n')
	}
	os.WriteFile(pagesIn, []byte(sp.String()), 0o644)

	// Pack B: separate Concordance index pack storing d:concordance/qemu (matching build_concordance_pack.py JSON).
	concIn := filepath.Join(dir, "conc.jsonl")
	concPayload := `{"topic":"qemu","canonical":"QEMU","mode":"composite","sources":[` +
		`{"subwiki":"alpinelinux","title":"alpinelinux/QEMU","bare":"QEMU","lang":"en","license":"CC-BY-SA-4.0","bytes":1800,"salience":1.25,"date":"2026-12-01","brief":"Alpine Linux documents QEMU virtualization."},` +
		`{"subwiki":"nixos","title":"nixos/QEMU","bare":"QEMU","lang":"en","license":"MIT","bytes":1600,"salience":1.20,"date":"2026-11-15","brief":"NixOS provides declarative QEMU virtual machine modules."},` +
		`{"subwiki":"frwiki","title":"frwiki/QEMU","bare":"QEMU","lang":"fr","license":"CC-BY-SA-3.0","bytes":1400,"salience":1.14,"date":"2026-10-10","brief":"QEMU est un logiciel libre de virtualisation."},` +
		`{"subwiki":"ncwiki","title":"ncwiki/QEMU","bare":"QEMU","lang":"en","license":"CC-BY-NC-SA-4.0","bytes":1500,"salience":1.17,"date":"2026-12-20","brief":"Non-commercial Tier-2 guide to QEMU."}` +
		`]}`
	cb, _ := json.Marshal(coldEntry{Title: "d:concordance/qemu", Text: concPayload})
	os.WriteFile(concIn, append(cb, '\n'), 0o644)

	packA := filepath.Join(dir, "packA")
	packB := filepath.Join(dir, "packB")
	if _, err := buildColdPacks(coldBuildOpts{Input: pagesIn, OutDir: packA, Name: "step-a-pages", NumShards: 2, BlockSize: 64}); err != nil {
		t.Fatal(err)
	}
	if _, err := buildColdPacks(coldBuildOpts{Input: concIn, OutDir: packB, Name: "step-a-conc", NumShards: 2, BlockSize: 64}); err != nil {
		t.Fatal(err)
	}

	// Mount BOTH packs via comma-separated -cold multi-mount!
	pool, err := openColdPool(packA+","+packB, 8)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })

	// Seed only tiny charters in Hot SQLite (0 articles imported into hot.db).
	mod := account(t, s, "steward", true)
	for title, text := range map[string]string{
		"alpinelinux": "---\nkind: published\ntitle: Alpine Linux Wiki\nlanguage: en\n---\nAlpine charter.\n",
		"nixos":       "---\nkind: published\ntitle: NixOS Wiki\nlanguage: en\n---\nNixOS charter.\n",
		"Newpedia":    "---\nkind: view\ntitle: Newpedia v.0 (Open Tier 1)\ndraws: \"*\"\nlicenses: [CC0-1.0, MIT, CC-BY-SA-3.0, CC-BY-SA-4.0, GFDL-1.3]\nlanguages: [en]\n---\nOpen English Tier-1 view.\n",
		"NCResearch":  "---\nkind: view\ntitle: Tier 2 Research View\ndraws: \"*\"\nlicenses: [CC-BY-NC-SA-4.0]\nlanguages: [en]\n---\nOpt-in NC view.\n",
	} {
		w, body := do("PUT", "/w/"+title, mod, text, "If-Match", `"0"`)
		if w.StatusCode != http.StatusNoContent {
			t.Fatalf("charter PUT %s failed: %d %s", title, w.StatusCode, body)
		}
	}
	var pagesBefore int
	s.r.QueryRow(`select count(*) from pages`).Scan(&pagesBefore)

	// 1. /QEMU compiles on-the-fly composite overview from cold Concordance (excludes Tier-2 NC, 0 SQLite writes).
	w, body := do("GET", "/QEMU", "", "")
	if w.StatusCode != http.StatusOK {
		t.Fatalf("GET /QEMU failed: %d", w.StatusCode)
	}
	if !strings.Contains(body, "Alpine Linux Wiki") || !strings.Contains(body, "NixOS Wiki") || strings.Contains(body, "Non-commercial Tier-2 guide") {
		t.Fatalf("/QEMU overview mismatch: alpine=%v nixos=%v leaked_nc=%v",
			strings.Contains(body, "Alpine Linux Wiki"), strings.Contains(body, "NixOS Wiki"), strings.Contains(body, "Non-commercial Tier-2 guide"))
	}

	// 2. /w/Newpedia/QEMU (kind: view with draws:"*", Tier-1 licenses, en language) filters out frwiki AND ncwiki!
	w, viewBody := do("GET", "/w/Newpedia/QEMU", "", "")
	if w.StatusCode != http.StatusOK {
		t.Fatalf("GET /w/Newpedia/QEMU failed: %d", w.StatusCode)
	}
	if !strings.Contains(viewBody, "Alpine Linux documents QEMU") || !strings.Contains(viewBody, "NixOS provides declarative QEMU") ||
		strings.Contains(viewBody, "logiciel libre") || strings.Contains(viewBody, "Non-commercial Tier-2") {
		t.Fatalf("/w/Newpedia/QEMU filtering failed: body=%s", viewBody[:min(len(viewBody), 600)])
	}

	// 3. /w/NCResearch/QEMU explicitly opts into CC-BY-NC-SA-4.0 and includes ncwiki.
	w, ncBody := do("GET", "/w/NCResearch/QEMU", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(ncBody, "Non-commercial Tier-2 guide") {
		t.Fatalf("/w/NCResearch/QEMU opt-in NC view failed: %d", w.StatusCode)
	}

	// Verify ZERO SQLite writes occurred across all cold views & overviews!
	var pagesAfter int
	s.r.QueryRow(`select count(*) from pages`).Scan(&pagesAfter)
	if pagesAfter != pagesBefore {
		t.Fatalf("expected 0 SQLite page writes during cold views, got +%d", pagesAfter-pagesBefore)
	}

	// 4. Copy-on-Write provenance pre-seeding on single cold ?edit AND bare topic synthesis ?edit.
	w, singleEdit := do("GET", "/w/alpinelinux/QEMU?edit", mod, "")
	if w.StatusCode != http.StatusOK || !strings.Contains(singleEdit, "derived_from: [alpinelinux/QEMU@rev42]") {
		t.Fatalf("single cold ?edit missing derived_from provenance: code=%d", w.StatusCode)
	}
	w, synthEdit := do("GET", "/w/QEMU?edit", mod, "")
	if w.StatusCode != http.StatusOK || !strings.Contains(synthEdit, "derived_from:") || !strings.Contains(synthEdit, "license: CC-BY-SA-4.0") ||
		!strings.Contains(synthEdit, "![[alpinelinux/QEMU]]") || strings.Contains(synthEdit, "ncwiki/QEMU") {
		t.Fatalf("topic synthesis ?edit missing expected provenance/transclusions: code=%d", w.StatusCode)
	}

	// 5. Cold-aware mod_embed: Hot page transcluding ![[alpinelinux/QEMU]] renders live content from Cold pack!
	w, _ = do("PUT", "/w/QEMU", mod, "---\nderived_from: [alpinelinux/QEMU@rev42]\nlicense: CC-BY-SA-4.0\n---\n# QEMU\n\n![[alpinelinux/QEMU]]\n", "If-Match", `"0"`)
	if w.StatusCode != http.StatusNoContent {
		t.Fatalf("Hot synthesis PUT failed: %d", w.StatusCode)
	}
	w, hotView := do("GET", "/w/QEMU", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(hotView, "Alpine Linux documents QEMU virtualization") {
		t.Fatalf("cold-aware mod_embed transclusion failed: code=%d", w.StatusCode)
	}
}

func TestColdMultiPackConcordanceMerge(t *testing.T) {
	dir := t.TempDir()
	writePack := func(name string, entries []coldEntry) string {
		in := filepath.Join(dir, name+".jsonl")
		var sb strings.Builder
		for _, e := range entries {
			b, _ := json.Marshal(e)
			sb.Write(b)
			sb.WriteByte('\n')
		}
		os.WriteFile(in, []byte(sb.String()), 0o644)
		out := filepath.Join(dir, name)
		if _, err := buildColdPacks(coldBuildOpts{Input: in, OutDir: out, Name: name, NumShards: 1, BlockSize: 32}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	modernPack := writePack("modern", []coldEntry{
		{Title: "wikivoyage/Amsterdam", Text: "---\nlicense: CC-BY-SA-4.0\n---\n# Amsterdam\n\nModern travel guide to Amsterdam canals and museums.\n"},
		{Title: "d:concordance/amsterdam", Text: `{"topic":"amsterdam","canonical":"Amsterdam","mode":"composite","sources":[{"subwiki":"wikivoyage","title":"wikivoyage/Amsterdam","bare":"Amsterdam","lang":"en","license":"CC-BY-SA-4.0","bytes":1200,"salience":1.10,"date":"2026-12-01","brief":"Modern travel guide to Amsterdam canals."}]}`},
	})
	vintagePack := writePack("vintage", []coldEntry{
		{Title: "eb1911/Amsterdam", Text: "---\nlicense: CC0-1.0\n---\n# Amsterdam\n\nHistorical 1911 encyclopedia entry on Amsterdam commerce.\n"},
		{Title: "d:concordance/amsterdam", Text: `{"topic":"amsterdam","canonical":"Amsterdam","mode":"composite","sources":[{"subwiki":"eb1911","title":"eb1911/Amsterdam","bare":"Amsterdam","lang":"en","license":"CC0-1.0","bytes":1400,"salience":1.15,"date":"1911-01-01","brief":"Historical 1911 encyclopedia entry on Amsterdam."}]}`},
	})

	pool, err := openColdPool(modernPack+","+vintagePack, 8)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })

	mod := account(t, s, "steward", true)
	for title, text := range map[string]string{
		"wikivoyage": "---\nkind: published\ntitle: Wikivoyage\n---\nModern travel guides.\n",
		"eb1911":     "---\nkind: published\ntitle: Britannica 1911\n---\nPublic domain 1911 edition.\n",
		"AllPedias":  "---\nkind: view\ntitle: Modern + Vintage\ndraws: \"*\"\n---\nCombined view.\n",
	} {
		w, body := do("PUT", "/w/"+title, mod, text, "If-Match", `"0"`)
		if w.StatusCode != http.StatusNoContent {
			t.Fatalf("charter PUT %s failed: %d %s", title, w.StatusCode, body)
		}
	}

	// 1. /Amsterdam merges BOTH modern and vintage packs AND shows "Write a page of its own".
	w, body := do("GET", "/Amsterdam", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(body, "Wikivoyage") || !strings.Contains(body, "Britannica 1911") || !strings.Contains(body, "Write a page of its own") {
		t.Fatalf("multi-pack /Amsterdam overview missing merged sources or derive link: code=%d wv=%v eb=%v derive=%v",
			w.StatusCode, strings.Contains(body, "Wikivoyage"), strings.Contains(body, "Britannica 1911"), strings.Contains(body, "Write a page of its own"))
	}

	// 2. /w/AllPedias/Amsterdam view renders both packs.
	w, viewBody := do("GET", "/w/AllPedias/Amsterdam", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(viewBody, "Modern travel guide") || !strings.Contains(viewBody, "Historical 1911") {
		t.Fatalf("multi-pack view missing sources: code=%d", w.StatusCode)
	}

	// 3. Viewing /w/wikivoyage/Amsterdam surfaces eb1911/Amsterdam in Elsewhere metadata.
	w, pageBody := do("GET", "/w/wikivoyage/Amsterdam", "", "", "Cookie", "elsewhere=1")
	if w.StatusCode != http.StatusOK || !strings.Contains(pageBody, "Britannica 1911") {
		t.Fatalf("cold page Elsewhere sidebar missing peer from second pack: code=%d", w.StatusCode)
	}

	// 4. Bare-topic ?edit synthesis merges transclusions from BOTH packs.
	w, synthBody := do("GET", "/w/Amsterdam?edit", mod, "")
	if w.StatusCode != http.StatusOK || !strings.Contains(synthBody, "![[wikivoyage/Amsterdam]]") || !strings.Contains(synthBody, "![[eb1911/Amsterdam]]") {
		t.Fatalf("multi-pack ?edit synthesis missing sources from both packs: code=%d", w.StatusCode)
	}
}

func TestColdPublishedSubwikiCopyOnWrite(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "pub.jsonl")
	b, _ := json.Marshal(coldEntry{Title: "osdev/QEMU", Text: "---\nsource_rev: r1\nlicense: CC0-1.0\n---\n# QEMU\n\nOSDev cold article.\n"})
	os.WriteFile(in, append(b, '\n'), 0o644)
	packDir := filepath.Join(dir, "pack")
	if _, err := buildColdPacks(coldBuildOpts{Input: in, OutDir: packDir, Name: "pub", NumShards: 1, BlockSize: 32}); err != nil {
		t.Fatal(err)
	}
	pool, err := openColdPool(packDir, 4)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })

	mod := account(t, s, "mod", true)
	editor := account(t, s, "alice", false)
	w, _ := do("PUT", "/w/osdev", mod, "---\nkind: published\ntitle: OSDev Wiki\n---\nOpen OSDev archive.\n", "If-Match", `"0"`)
	if w.StatusCode != http.StatusNoContent {
		t.Fatalf("charter PUT failed: %d", w.StatusCode)
	}

	// Existing cold page inside kind: published subwiki MUST allow CoW edit by regular signed-in user.
	w, body := do("PUT", "/w/osdev/QEMU", editor, "---\nderived_from: [osdev/QEMU@r1]\nlicense: CC0-1.0\n---\n# QEMU\n\nCorrected typo.\n", "If-Match", `"0"`)
	if w.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on CoW save of cold page in kind:published subwiki, got %d: %s", w.StatusCode, body)
	}

	// Nonexistent title inside kind: published subwiki MUST still be refused (403).
	w, _ = do("PUT", "/w/osdev/DoesNotExist", editor, "# Brand new\n\nNot in cold pack.\n", "If-Match", `"0"`)
	if w.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on nonexistent page in kind:published subwiki, got %d", w.StatusCode)
	}
}

func TestColdOverviewLargeFanOutNoExtraReads(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "fanout.jsonl")
	var srcs []concordanceSource
	var sb strings.Builder
	for i := 1; i <= 25; i++ {
		sub := fmt.Sprintf("wiki%02d", i)
		title := sub + "/Water"
		e, _ := json.Marshal(coldEntry{Title: title, Text: fmt.Sprintf("# Water\n\nArticle %d about water.\n", i)})
		sb.Write(e)
		sb.WriteByte('\n')
		srcs = append(srcs, concordanceSource{
			Subwiki: sub, Title: title, Bare: "Water", Lang: "en",
			License: "CC-BY-SA-4.0", Bytes: 1200 + i*10, Salience: 1.08,
			Date: "2026-12-01", Brief: fmt.Sprintf("Brief summary %d about water.", i),
		})
	}
	recJSON, _ := json.Marshal(concordanceRecord{Topic: "water", Canonical: "Water", Mode: "composite", Sources: srcs})
	ce, _ := json.Marshal(coldEntry{Title: "d:concordance/water", Text: string(recJSON)})
	sb.Write(ce)
	sb.WriteByte('\n')
	os.WriteFile(in, []byte(sb.String()), 0o644)

	packDir := filepath.Join(dir, "pack")
	if _, err := buildColdPacks(coldBuildOpts{Input: in, OutDir: packDir, Name: "fanout", NumShards: 2, BlockSize: 32}); err != nil {
		t.Fatal(err)
	}
	pool, err := openColdPool(packDir, 4)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })

	before := pool.lookups.Load()
	w, body := do("GET", "/Water", "", "")
	after := pool.lookups.Load()
	if w.StatusCode != http.StatusOK || !strings.Contains(body, "25 articles have this title") || !strings.Contains(body, "Brief summary 25 about water.") {
		t.Fatalf("large fan-out /Water overview failed: code=%d", w.StatusCode)
	}
	if delta := after - before; delta > 2 {
		t.Fatalf("expected >20-source fast path to avoid per-source cold reads (<=2 lookups), got %d lookups", delta)
	}
}

func buildCustomColdPack(t *testing.T, name string, shards int, entries []coldEntry) string {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, name+".jsonl")
	var sb strings.Builder
	for _, e := range entries {
		b, _ := json.Marshal(e)
		sb.Write(b)
		sb.WriteByte('\n')
	}
	if err := os.WriteFile(in, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, name)
	if _, err := buildColdPacks(coldBuildOpts{Input: in, OutDir: out, Name: name, NumShards: shards, BlockSize: 32}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCold58_1SlowRemoteDoesNotBlockSavesOrOrdinaryPages(t *testing.T) {
	packDir := buildCustomColdPack(t, "slow", 1, []coldEntry{
		{Title: "aa/Apple", Text: "# Apple\n\nPacked apple article.\n"},
		{Title: "d:concordance/home", Text: `{"topic":"home","canonical":"Home","mode":"composite","sources":[{"subwiki":"aa","title":"aa/Home","bare":"Home","lang":"en","license":"CC0-1.0","bytes":800,"salience":0.9,"date":"1911-01-01","brief":"Packed home entry."}]}`},
	})

	var shardDelay atomic.Int64
	var shardHits atomic.Int64
	fs := http.FileServer(http.Dir(packDir))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".npk") {
			shardHits.Add(1)
			if d := time.Duration(shardDelay.Load()); d > 0 {
				select {
				case <-time.After(d):
				case <-r.Context().Done():
					return
				}
			}
		}
		fs.ServeHTTP(w, r)
	}))
	defer ts.Close()

	pool, err := openColdPool(ts.URL, 4)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })

	mod := account(t, s, "mod", true)
	ed := account(t, s, "alice", false)
	if w, _ := do("PUT", "/w/aa", mod, "---\nkind: published\ntitle: Archive A\n---\nPublished archive.\n", "If-Match", `"0"`); w.StatusCode != http.StatusNoContent {
		t.Fatalf("charter PUT failed: %d", w.StatusCode)
	}
	if w, _ := do("PUT", "/w/Home", ed, "# Home\n\nOrdinary wiki page.\n", "If-Match", `"0"`); w.StatusCode != http.StatusNoContent {
		t.Fatalf("Home PUT failed: %d", w.StatusCode)
	}

	// Enable 350ms latency per remote shard read (3 reads = >1s if uncached).
	shardDelay.Store(int64(350 * time.Millisecond))
	shardHits.Store(0)

	// 1. Ordinary page view with Elsewhere closed must make ZERO remote reads and finish quickly.
	t0 := time.Now()
	w, _ := do("GET", "/w/Home", "", "")
	viewDur := time.Since(t0)
	if w.StatusCode != http.StatusOK {
		t.Fatalf("GET /w/Home failed: %d", w.StatusCode)
	}
	if got := shardHits.Load(); got != 0 {
		t.Fatalf("ordinary page view with Elsewhere closed made %d remote shard reads, want 0", got)
	}
	if viewDur > 200*time.Millisecond {
		t.Fatalf("ordinary page view took %v, expected <200ms", viewDur)
	}

	// 2. Ordinary page view with Elsewhere OPEN must respect short timeout and still render cleanly.
	oldTimeout := coldElsewhereTimeout
	coldElsewhereTimeout = 120 * time.Millisecond
	t.Cleanup(func() { coldElsewhereTimeout = oldTimeout })
	t1 := time.Now()
	w, body := do("GET", "/w/Home", "", "", "Cookie", "elsewhere=1")
	openDur := time.Since(t1)
	if w.StatusCode != http.StatusOK || !strings.Contains(body, "Ordinary wiki page") {
		t.Fatalf("GET /w/Home with Elsewhere open failed: code=%d", w.StatusCode)
	}
	if openDur > 500*time.Millisecond {
		t.Fatalf("GET /w/Home with Elsewhere open blocked for %v, expected short timeout", openDur)
	}

	// 3. Slow save in published subwiki aa must NOT hold SQLite's write lock during remote I/O.
	done := make(chan int, 1)
	go func() {
		resp, _ := do("PUT", "/w/aa/NotInPack", ed, "# New\n\nAttempt.\n", "If-Match", `"0"`)
		done <- resp.StatusCode
	}()
	time.Sleep(40 * time.Millisecond)

	t2 := time.Now()
	w2, _ := do("PUT", "/w/OtherPage", ed, "# Other\n\nSaved concurrently.\n", "If-Match", `"0"`)
	otherDur := time.Since(t2)
	if w2.StatusCode != http.StatusNoContent {
		t.Fatalf("concurrent save of OtherPage failed: %d", w2.StatusCode)
	}
	if otherDur > 250*time.Millisecond {
		t.Fatalf("concurrent save waited %v for slow published-subwiki remote lookup (write lock held!)", otherDur)
	}
	if code := <-done; code != http.StatusForbidden {
		t.Fatalf("expected 403 for nonexistent page in published subwiki, got %d", code)
	}
}

func TestCold58_2FailedRemoteReadNotCachedAsOverview(t *testing.T) {
	// Use 2 shards so d:concordance/apple and aa/Apple can fail independently, or fail on block read after concordance.
	// Build two separate packs: one holds concordance (always healthy), one holds the article (toggled).
	concDir := buildCustomColdPack(t, "conc", 1, []coldEntry{
		{Title: "d:concordance/apple", Text: `{"topic":"apple","canonical":"Apple","mode":"composite","sources":[{"subwiki":"aa","title":"aa/Apple","bare":"Apple","lang":"en","license":"CC0-1.0","bytes":1200,"salience":1.1,"date":"1911-01-01","brief":"Short apple summary."}]}`},
	})
	artDir := buildCustomColdPack(t, "art", 1, []coldEntry{
		{Title: "aa/Apple", Text: "# Apple\n\nFull encyclopedic article about apples in East Lothian.\n"},
	})

	var failArticle atomic.Bool
	artFS := http.FileServer(http.Dir(artDir))
	artTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failArticle.Load() && strings.HasSuffix(r.URL.Path, ".npk") {
			http.Error(w, "temporary outage", http.StatusServiceUnavailable)
			return
		}
		artFS.ServeHTTP(w, r)
	}))
	defer artTS.Close()

	oldRetry := coldShardRetry
	coldShardRetry = 20 * time.Millisecond
	t.Cleanup(func() { coldShardRetry = oldRetry })

	pool, err := openColdPool(concDir+","+artTS.URL, 4)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })

	// First GET /Apple while article pack is down -> shows short description, must NOT cache.
	failArticle.Store(true)
	w, body1 := do("GET", "/Apple", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(body1, "Short apple summary.") {
		t.Fatalf("degraded /Apple failed: code=%d body=%s", w.StatusCode, body1)
	}
	if strings.Contains(body1, "Full encyclopedic article") {
		t.Fatalf("unexpected full text while article pack was down")
	}

	// Bring article pack back WITHOUT editing any SQLite page; next GET /Apple must show full text.
	failArticle.Store(false)
	time.Sleep(35 * time.Millisecond)
	w, body2 := do("GET", "/Apple", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(body2, "Full encyclopedic article about apples in East Lothian.") {
		t.Fatalf("recovered /Apple still served stale cached brief:\n%s", body2)
	}
}

func TestCold58_3CorrectedDifferentTitleUpdatesOverviewAndView(t *testing.T) {
	packDir := buildCustomColdPack(t, "diff", 1, []coldEntry{
		{Title: "aa/Apple (fruit)", Text: "---\nlicense: CC0-1.0\n---\n# Apple (fruit)\n\nOld cold apple text from pack.\n"},
		{Title: "d:concordance/apple", Text: `{"topic":"apple","canonical":"Apple","mode":"composite","sources":[{"subwiki":"aa","title":"aa/Apple (fruit)","bare":"Apple (fruit)","lang":"en","license":"CC0-1.0","bytes":1200,"salience":1.1,"date":"1911-01-01","brief":"Old cold brief description."}]}`},
	})
	pool, err := openColdPool(packDir, 4)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })

	mod := account(t, s, "mod", true)
	ed := account(t, s, "alice", false)
	for title, text := range map[string]string{
		"aa": "---\nkind: published\ntitle: Archive A\n---\nArchive.\n",
		"V":  "---\nkind: view\ntitle: My View\ndraws: aa\n---\nView of aa.\n",
	} {
		if w, b := do("PUT", "/w/"+title, mod, text, "If-Match", `"0"`); w.StatusCode != http.StatusNoContent {
			t.Fatalf("charter %s failed: %d %s", title, w.StatusCode, b)
		}
	}

	// Prime cache with cold overview and view.
	w, ov0 := do("GET", "/Apple", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(ov0, "Old cold apple text") {
		t.Fatalf("initial /Apple failed: code=%d", w.StatusCode)
	}
	w, vw0 := do("GET", "/w/V/Apple", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(vw0, "Old cold brief description.") {
		t.Fatalf("initial /w/V/Apple failed: code=%d", w.StatusCode)
	}

	// Rev 1 CoW correction of aa/Apple (fruit).
	w, b := do("PUT", "/w/aa/Apple_(fruit)", ed, "---\nlicense: CC0-1.0\n---\n# Apple (fruit)\n\nCorrected rev 1 apple text.\n", "If-Match", `"0"`)
	if w.StatusCode != http.StatusNoContent {
		t.Fatalf("rev 1 PUT failed: %d %s", w.StatusCode, b)
	}
	w, ov1 := do("GET", "/Apple", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(ov1, "Corrected rev 1 apple text.") || strings.Contains(ov1, "Old cold apple text") {
		t.Fatalf("/Apple after rev 1 correction still showed old text:\n%s", ov1)
	}
	w, vw1 := do("GET", "/w/V/Apple", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(vw1, "Corrected rev 1 apple text.") || strings.Contains(vw1, "Old cold brief description.") {
		t.Fatalf("/w/V/Apple after rev 1 correction still showed old description:\n%s", vw1)
	}

	// Rev 2 update (pages.id unchanged!) must ALSO invalidate overview cache and update view.
	p, err := s.find("aa/Apple (fruit)")
	if err != nil {
		t.Fatal(err)
	}
	w, b = do("PUT", "/w/aa/Apple_(fruit)", ed, "---\nlicense: CC0-1.0\n---\n# Apple (fruit)\n\nCorrected rev 2 apple text.\n", "If-Match", fmt.Sprintf(`"%d"`, p.Rev))
	if w.StatusCode != http.StatusNoContent {
		t.Fatalf("rev 2 PUT failed: %d %s", w.StatusCode, b)
	}
	w, ov2 := do("GET", "/Apple", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(ov2, "Corrected rev 2 apple text.") {
		t.Fatalf("/Apple after rev 2 update still showed rev 1:\n%s", ov2)
	}
	w, vw2 := do("GET", "/w/V/Apple", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(vw2, "Corrected rev 2 apple text.") {
		t.Fatalf("/w/V/Apple after rev 2 update still showed rev 1:\n%s", vw2)
	}
}

func TestCold58_4ShardRetry503ButtonAndCanonicalTitle(t *testing.T) {
	// 58.4(b): "Write a page of its own" must NOT appear on a wiki without any mounted cold pack.
	{
		sNoPack, doNoPack := setup(t)
		ed := account(t, sNoPack, "alice", false)
		doNoPack("PUT", "/w/Notes", ed, "# Notes\n\nSubwiki.\n", "If-Match", `"0"`)
		doNoPack("PUT", "/w/Notes/Plough", ed, "# Plough\n\nA plough in Notes.\n", "If-Match", `"0"`)
		w, body := doNoPack("GET", "/Plough", "", "")
		if w.StatusCode != http.StatusOK {
			t.Fatalf("no-pack /Plough failed: %d", w.StatusCode)
		}
		if strings.Contains(body, "Write a page of its own") {
			t.Fatalf("no-pack overview should not show 'Write a page of its own':\n%s", body)
		}
	}

	// 58.4(a) & 58.4(c): Shard failure retries after cooldown, answers 503 (not 404 or 403),
	// and PUT /w/aa/apple stores under canonical pack title "aa/Apple".
	packDir := buildCustomColdPack(t, "retry", 1, []coldEntry{
		{Title: "aa/Apple", Text: "# Apple\n\nPacked apple text.\n"},
	})
	var failShard atomic.Bool
	fs := http.FileServer(http.Dir(packDir))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failShard.Load() && strings.HasSuffix(r.URL.Path, ".npk") {
			http.Error(w, "shard down", http.StatusInternalServerError)
			return
		}
		fs.ServeHTTP(w, r)
	}))
	defer ts.Close()

	oldRetry := coldShardRetry
	coldShardRetry = 30 * time.Millisecond
	t.Cleanup(func() { coldShardRetry = oldRetry })

	pool, err := openColdPool(ts.URL, 4)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })

	mod := account(t, s, "mod", true)
	ed := account(t, s, "alice", false)
	if w, _ := do("PUT", "/w/aa", mod, "---\nkind: published\ntitle: Archive A\n---\nArchive.\n", "If-Match", `"0"`); w.StatusCode != http.StatusNoContent {
		t.Fatalf("charter PUT failed: %d", w.StatusCode)
	}

	// While shard fails: GET returns 503 (not 404) and PUT returns 503 (not 403 "only added in bulk").
	failShard.Store(true)
	w, _ := do("GET", "/w/aa/Apple", "", "")
	if w.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET on failed shard: got %d, want 503", w.StatusCode)
	}
	w, putBody := do("PUT", "/w/aa/Apple", ed, "# Apple\n\nFix.\n", "If-Match", `"0"`)
	if w.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("PUT on failed shard: got %d (%s), want 503", w.StatusCode, putBody)
	}

	// Shard recovers after cooldown -> GET returns 200 and PUT /w/aa/apple saves as "aa/Apple".
	failShard.Store(false)
	time.Sleep(50 * time.Millisecond)
	w, body := do("GET", "/w/aa/Apple", "", "")
	if w.StatusCode != http.StatusOK || !strings.Contains(body, "Packed apple text.") {
		t.Fatalf("GET after shard recovery failed: code=%d", w.StatusCode)
	}
	w, putBody = do("PUT", "/w/aa/apple", ed, "# Apple\n\nCorrected with lowercase URL.\n", "If-Match", `"0"`)
	if w.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT /w/aa/apple failed: %d %s", w.StatusCode, putBody)
	}
	p, err := s.find("aa/apple")
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "aa/Apple" {
		t.Fatalf("PUT /w/aa/apple stored title %q, want canonical pack title %q", p.Title, "aa/Apple")
	}
}

// coldRemote serves a pack folder; with its status set it answers that, as a remote that is down.
func coldRemote(t *testing.T, dir string) (url string, status *atomic.Int64) {
	status = &atomic.Int64{}
	files := http.FileServer(http.Dir(dir))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c := int(status.Load()); c != 0 {
			http.Error(w, "down", c)
			return
		}
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL, status
}

// The first edit of a cold page keeps the archive's text as the version before it, for undo and for
// a clean-up after a vandal, who would otherwise count as the one who made the page.
func TestCold62_1ArchiveTextStaysInHistory(t *testing.T) {
	pool, err := openColdPool(buildCustomColdPack(t, "a", 1, []coldEntry{{Title: "Apple", Text: "# Apple\n\nGood text, see https://a.example https://b.example https://c.example https://d.example.\n"}}), 1)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })
	mod, bad := account(t, s, "mod", true), account(t, s, "bad", false)
	if w, b := do("PUT", "/w/apple", bad, "Nonsense.\n", "If-Match", `"0"`); w.StatusCode != http.StatusNoContent {
		t.Fatal(w.StatusCode, b)
	}
	p, err := s.find("Apple")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.r.Query(`select id, author from revisions where page=? order by id`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	var by []string
	for rows.Next() {
		var id int64
		var a string
		rows.Scan(&id, &a)
		ids, by = append(ids, id), append(by, a)
	}
	rows.Close()
	if strings.Join(by, " ") != "import bad" {
		t.Fatalf("versions by %q, want the archive's and the edit", by)
	}
	if text, _, _ := s.text(ids[0]); !strings.Contains(text, "Good text") {
		t.Errorf("the first version is %q", text)
	}
	if _, raw := do("GET", "/w/Apple?raw", "", ""); raw != "Nonsense.\n" {
		t.Errorf("current text %q", raw)
	}
	w, b := do("POST", "/s/patrol", mod, "do=clean&name=bad", "Content-Type", "application/x-www-form-urlencoded")
	if w.StatusCode == http.StatusNotFound {
		t.Skip("without the module patrol")
	}
	if _, raw := do("GET", "/w/Apple?raw", "", ""); w.StatusCode != http.StatusOK || !strings.Contains(raw, "Good text") {
		t.Errorf("after the clean-up (%d %s) the page is %q", w.StatusCode, b, raw)
	}
}

// A browser or cache must ask again each time, or the editor sees the archive's text after saving.
func TestCold62_2ColdAnswersAreNotReused(t *testing.T) {
	pool, err := openColdPool(buildCustomColdPack(t, "a", 1, []coldEntry{{Title: "Apple", Text: "# Apple\n\nOld.\n"}}), 1)
	if err != nil {
		t.Fatal(err)
	}
	s, do := setup(t)
	attachCold(s.Store, pool)
	t.Cleanup(func() { stopCold(s.Store) })
	for _, u := range []string{"/w/Apple", "/w/Apple?raw", "/w/Apple?brief", "/s/cold/lookup?title=Apple"} {
		if w, _ := do("GET", u, "", ""); w.StatusCode != http.StatusOK || !strings.Contains(w.Header.Get("Cache-Control"), "no-cache") {
			t.Errorf("%s: %d, Cache-Control %q", u, w.StatusCode, w.Header.Get("Cache-Control"))
		}
	}
	do("PUT", "/w/Apple", account(t, s, "ann", false), "# Apple\n\nNew.\n", "If-Match", `"0"`)
	if w, raw := do("GET", "/w/Apple?raw", "", "", "If-None-Match", `"0"`); w.StatusCode != http.StatusOK || !strings.Contains(raw, "New.") {
		t.Errorf("after the edit: %d %q", w.StatusCode, raw)
	}
}

// A remote pack that is down keeps nobody from writing new pages, and the wiki starts without it.
func TestCold62_3RemoteDown(t *testing.T) {
	defer func(d time.Duration) { coldMountRetry = d }(coldMountRetry)
	coldMountRetry = 20 * time.Millisecond
	local := buildCustomColdPack(t, "near", 1, []coldEntry{{Title: "Near", Text: "# Near\n\nLocal text.\n"}})
	far := buildCustomColdPack(t, "far", 1, []coldEntry{{Title: "Far", Text: "# Far\n\nRemote text.\n"}})
	for _, both := range []bool{false, true} {
		url, status := coldRemote(t, far)
		status.Store(http.StatusServiceUnavailable)
		spec := url
		if both {
			spec = local + "," + url
		}
		s, do := setup(t)
		mod := account(t, s, "mod", true)
		if w, b := do("PUT", "/w/aa", mod, "---\nkind: published\ntitle: A\n---\nc\n", "If-Match", `"0"`); w.StatusCode != http.StatusNoContent {
			t.Fatal(w.StatusCode, b)
		}
		defer func(p string) { coldPathFlag = p }(coldPathFlag)
		coldPathFlag = spec
		if _, err := openColdPool(spec, 1); err == nil {
			t.Error("the commands should say that the pack is not there")
		}
		if err := startCold(s.Store); err != nil {
			t.Fatalf("the wiki doesn't start: %v", err)
		}
		t.Cleanup(func() { stopCold(s.Store) })
		if w, b := do("GET", "/w/New_page?edit", mod, ""); w.StatusCode != http.StatusOK || !strings.Contains(b, "cold-banner") || !strings.Contains(b, "<textarea") {
			t.Errorf("editor of a new page: %d", w.StatusCode)
		}
		if w, _ := do("GET", "/w/New_page?edit", "", ""); w.StatusCode != http.StatusSeeOther {
			t.Errorf("editor without an account: %d", w.StatusCode)
		}
		if w, b := do("PUT", "/w/New_page", mod, "# New\n\nx\n", "If-Match", `"0"`); w.StatusCode != http.StatusNoContent {
			t.Errorf("save of a new page: %d %s", w.StatusCode, b)
		}
		for _, u := range []string{"/w/Far", "/w/aa/Pear?edit"} {
			if w, _ := do("GET", u, mod, ""); w.StatusCode != http.StatusServiceUnavailable {
				t.Errorf("%s: %d, want 503", u, w.StatusCode)
			}
		}
		if w, _ := do("GET", "/w/Near?raw", "", ""); both && w.StatusCode != http.StatusOK {
			t.Errorf("the local pack beside it: %d", w.StatusCode)
		}
		status.Store(0)
		for end := time.Now().Add(5 * time.Second); getCold(s.Store).isDown() && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		if w, raw := do("GET", "/w/Far?raw", "", ""); w.StatusCode != http.StatusOK || !strings.Contains(raw, "Remote text") {
			t.Errorf("after the remote is back: %d %q", w.StatusCode, raw)
		}
		if w, _ := do("GET", "/w/Near?raw", "", ""); both && w.StatusCode != http.StatusOK {
			t.Errorf("the local pack after that: %d", w.StatusCode)
		}
	}
	url, status := coldRemote(t, far)
	status.Store(http.StatusNotFound)
	if _, err := openColdPools(url, 1, true); err == nil {
		t.Error("a wrong address should stop the start")
	}
}

// Blocks end at about 1 MB of text, since one page can only be read by unpacking its whole block.
func TestCold62_4LargePagesGetSmallBlocks(t *testing.T) {
	var l []coldEntry
	for i := range 40 {
		l = append(l, coldEntry{Title: fmt.Sprintf("Big %d", i), Text: fmt.Sprintf("# %d\n\n", i) + strings.Repeat("Some words of text. ", 1000*(1+i%3*20)) + "\n"})
	}
	for i := range 300 {
		l = append(l, coldEntry{Title: fmt.Sprintf("Small %d", i), Text: fmt.Sprintf("# Small %d\n", i)})
	}
	in := filepath.Join(t.TempDir(), "in.jsonl")
	f, err := os.Create(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range l {
		json.NewEncoder(f).Encode(e)
	}
	f.Close()
	dir := t.TempDir()
	if _, err := buildColdPacks(coldBuildOpts{Input: in, OutDir: dir, NumShards: 1}); err != nil {
		t.Fatal(err)
	}
	pool, err := openColdPool(dir, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, e := range l {
		got, _, ok, err := pool.Get(e.Title)
		if err != nil || !ok || got.Text != tidy(e.Text) {
			t.Fatalf("%s: found %v, %v, %d bytes of %d", e.Title, ok, err, len(got.Text), len(e.Text))
		}
	}
	for b := range pool.shards[0].hdr.NumBlocks {
		block, err := pool.shards[0].readBlock(t.Context(), uint32(b))
		size := 0
		for _, e := range block {
			size += len(e.Title) + len(e.Text)
		}
		if err != nil || len(block) == 0 || len(block) > npkDefaultBlock || len(block) > 1 && size > npkBlockBytes {
			t.Errorf("block %d: %v, %d pages, %d bytes", b, err, len(block), size)
		}
	}
}
