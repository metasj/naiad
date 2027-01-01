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
	"testing"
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

