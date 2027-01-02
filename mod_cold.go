//go:build !no_cold

package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"container/list"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zstd"
)

// ---- Cold packs (Ga-scale sharded read-only entries with Copy-on-Write promotion)
//
// Billions of entries cannot live comfortably in one writable SQLite database. Cold packs hold
// immutable entries in N deterministic sharded files (shard-0000.npk .. shard-XXXX.npk) alongside
// manifest.json, either on local disk or on an HTTP Range-capable object bucket (Cloudflare R2, S3,
// Hugging Face Hub). Each shard packs up to 255 entries (default 128) per solid zstd frame with an
// optional trained dictionary and a 2-level sorted 12-byte hash index (coarse 8-byte keys in RAM;
// 4 KB leaf pages on disk/HTTP).
//
// Reading a page checks live SQLite first, then falls through to cold packs via Module.Missing.
// Editing any cold page saves revision 1 into live SQLite (Copy-on-Write), shadowing the cold copy.
// Moderator deletion in live SQLite also shadows the cold copy without modifying immutable packs.

const (
	npkMagic          = "NPK1"
	npkVersion        = 2
	npkHeaderSize     = 64
	npkIndexRecV1     = 16 // v1: uint64 hash + uint32 blockIdx + uint16 inBlockIdx + uint16 flags
	npkIndexRecV2     = 12 // v2: uint64 hash + uint24 blockIdx + uint8 inBlockIdx (-25% index bytes)
	npkBlockRecSize   = 12 // uint64 offset + uint32 compLen
	npkDefaultBlock   = 128
	npkDefaultCoarse  = 341 // 341 * 12 = 4092 B per 4 KB index leaf page
	npkBlockPageBytes = 4096
	npkBlockBytes     = 1 << 20            // a block also ends at about 1 MB of text, since reading one page unpacks all of it
	coldCacheControl  = "public, no-cache" // ask each time: the page can be edited or deleted at any moment
)

var (
	coldPathFlag  string
	coldCacheFlag int

	coldMu         sync.RWMutex
	coldByDB       = map[*sql.DB]*coldPool{}
	coldHTTP       = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConns: 64, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second}}
	coldShardRetry = 5 * time.Second
	coldMountRetry = 15 * time.Second       // how often to try a remote pack that was down at the start
	coldEditWait   = 3 * time.Second        // longest wait for a remote pack before an editor opens, or a new page is saved
	coldUnpack     = make(chan struct{}, 2) // blocks being unpacked at once, as older packs can have very large ones
)

func init() {
	coldMounted = func(s *Store) bool {
		return s != nil && getCold(s) != nil
	}
	coldGetRaw = func(s *Store, title string) (string, string, bool, error) {
		if s == nil {
			return "", "", false, nil
		}
		if p, err := s.find(title); err == nil && p.Deleted {
			return "", "", false, nil
		}
		pool := getCold(s)
		if pool == nil {
			return "", "", false, nil
		}
		e, _, ok, err := pool.Get(title)
		if err != nil {
			return "", "", false, err
		}
		if !ok {
			return "", "", false, nil
		}
		return e.Title, e.Text, true, nil
	}
	coldGetAllRaw = func(ctx context.Context, s *Store, title string, includeRemote bool) ([]string, error) {
		if s == nil {
			return nil, nil
		}
		pool := getCold(s)
		if pool == nil {
			return nil, nil
		}
		if ctx == nil {
			ctx = context.Background()
		}
		return pool.GetAllCtx(ctx, title, includeRemote)
	}
	coldPrepareSave = func(s *Store, title string, needRemote bool) (string, string, bool, error) {
		if s == nil {
			return "", "", false, nil
		}
		pool := getCold(s)
		if pool == nil {
			return "", "", false, nil
		}
		return pool.prepareSave(title, needRemote)
	}
	register(Module{
		Name: "cold",
		Flags: func(f *flag.FlagSet) {
			f.StringVar(&coldPathFlag, "cold", "", "cold pack directory or HTTP Range URL (comma-separated for multiple packs)")
			f.IntVar(&coldCacheFlag, "cold-cache", 32, "cold pack LRU cache size in MB")
		},
		Start:   startCold,
		Stop:    stopCold,
		Missing: coldMissing,
		Exist:   coldExist,
		Routes:  coldRoutes,
		Pages: []SpecialPage{
			{Order: 80, Name: "cold", What: "Cold packs"},
		},
		Usage: `  cold build -in PATH -out DIR   build sharded .npk cold packs from .jsonl/.jsonl.gz or .md folder
  cold get -packs PATH TITLE     look up one entry from local or HTTP Range cold packs
  cold stats -packs PATH         inspect cold pack manifest and compression ratios
  cold merge -out DIR DIR ...    merge shard manifests produced by parallel builders
`,
		Early: map[string]func(db, files string, args []string) error{
			"cold": coldCLI,
		},
	})
}

// ---- Manifest & Shard structures

type coldManifest struct {
	Version        int                      `json:"version"`
	Name           string                   `json:"name"`
	NumShards      int                      `json:"num_shards,omitempty"`
	TotalEntries   uint64                   `json:"total_entries"`
	TotalRawBytes  uint64                   `json:"total_raw_bytes"`
	TotalPackBytes uint64                   `json:"total_pack_bytes"`
	BlockSize      int                      `json:"block_size,omitempty"`
	CreatedAt      string                   `json:"created_at"`
	Shards         []coldShardInfo          `json:"shards,omitempty"`
	Collections    []coldCollectionManifest `json:"collections,omitempty"`
}

type coldCollectionManifest struct {
	Name           string          `json:"name"`
	Prefix         string          `json:"prefix"` // folded prefix e.g. "work/" or "book/" ("" = catch-all)
	Root           string          `json:"root"`   // relative subdir or URL path under manifest root
	NumShards      int             `json:"num_shards"`
	TotalEntries   uint64          `json:"total_entries"`
	TotalRawBytes  uint64          `json:"total_raw_bytes"`
	TotalPackBytes uint64          `json:"total_pack_bytes"`
	BlockSize      int             `json:"block_size"`
	Shards         []coldShardInfo `json:"shards"`
}

type coldShardInfo struct {
	ID      int    `json:"id"`
	File    string `json:"file"`
	Entries uint64 `json:"entries"`
	Size    uint64 `json:"size"`
	SHA256  string `json:"sha256,omitempty"`
}

type npkHeader struct {
	Version           uint32
	BlockSize         uint32
	CoarseStride      uint32
	NumEntries        uint64
	NumBlocks         uint64
	DictOffset        uint64
	DictLen           uint32
	CoarseCount       uint32
	IndexOffset       uint64
	BlocksTableOffset uint64
}

type coldEntry struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// ---- Range source abstraction (local file or HTTP Range-request bucket)

type rangeSource interface {
	ReadRange(ctx context.Context, off int64, n int) ([]byte, error)
	Close() error
}

type fileRangeSource struct{ f *os.File }

func (r *fileRangeSource) ReadRange(_ context.Context, off int64, n int) ([]byte, error) {
	buf := make([]byte, n)
	got, err := r.f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:got], nil
}
func (r *fileRangeSource) Close() error { return r.f.Close() }

type httpRangeSource struct {
	url   string
	reqs  *atomic.Int64
	bytes *atomic.Int64
}

func (r *httpRangeSource) ReadRange(ctx context.Context, off int64, n int) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", r.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+int64(n)-1))
	resp, err := coldHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cold HTTP range %s: status %d", r.url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(n)+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		// Server ignored Range header; slice safely if within payload.
		if int(off) >= len(data) {
			return nil, io.EOF
		}
		end := min(len(data), int(off)+n)
		data = data[off:end]
	}
	r.reqs.Add(1)
	r.bytes.Add(int64(len(data)))
	return data, nil
}
func (r *httpRangeSource) Close() error { return nil }

// ---- Bounded thread-safe LRU cache for index leaves and decoded blocks

type coldLRU struct {
	mu    sync.Mutex
	max   int64
	used  int64
	items map[string]*list.Element
	order *list.List
}

type lruItem struct {
	key  string
	val  any
	size int64
}

func newColdLRU(maxBytes int64) *coldLRU {
	if maxBytes < 1<<20 {
		maxBytes = 1 << 20
	}
	return &coldLRU{max: maxBytes, items: map[string]*list.Element{}, order: list.New()}
}

func (c *coldLRU) get(k string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*lruItem).val, true
	}
	return nil, false
}

func (c *coldLRU) put(k string, v any, size int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		it := el.Value.(*lruItem)
		c.used += size - it.size
		it.val, it.size = v, size
		c.order.MoveToFront(el)
	} else {
		el := c.order.PushFront(&lruItem{key: k, val: v, size: size})
		c.items[k] = el
		c.used += size
	}
	for c.used > c.max && c.order.Len() > 0 {
		back := c.order.Back()
		it := back.Value.(*lruItem)
		delete(c.items, it.key)
		c.used -= it.size
		c.order.Remove(back)
	}
}

// ---- Shard reader & Pool

type coldShard struct {
	info    coldShardInfo
	pool    *coldPool
	mu      sync.Mutex
	opened  bool
	err     error
	retryAt time.Time
	src     rangeSource
	hdr     npkHeader
	coarse  []uint64
	dec     *zstd.Decoder
}

type coldSubPool struct {
	prefix string // folded prefix ("" = default)
	root   string
	shards []*coldShard
}

type coldPool struct {
	root     string
	isHTTP   bool
	manifest coldManifest
	shards   []*coldShard  // single-collection fast path
	subs     []coldSubPool // multi-collection prefix-routed path (sorted longest prefix first)
	mounts   []*coldPool   // comma-separated multi-pack mount path
	down     error         // a remote pack that could not be reached at the start; every read says so
	cache    *coldLRU

	lookups   atomic.Int64
	hits      atomic.Int64
	misses    atomic.Int64
	httpReqs  atomic.Int64
	httpBytes atomic.Int64
}

func openColdPool(root string, cacheMB int) (*coldPool, error) {
	return openColdPools(root, cacheMB, false)
}

// errColdDown marks a remote pack that may answer later, unlike a wrong address or a broken manifest.
var errColdDown = errors.New("cold pack not reachable")

// openColdPools opens the packs. With lenient, a remote pack that can't be reached now takes its
// place all the same, and answers every read with an error until remount finds it.
func openColdPools(root string, cacheMB int, lenient bool) (*coldPool, error) {
	open := func(part string, cache *coldLRU) (*coldPool, error) {
		p, err := openSingleColdPool(part, cache)
		if lenient && errors.Is(err, errColdDown) {
			log.Printf("%v; trying again every %s", err, coldMountRetry)
			return &coldPool{root: strings.TrimRight(part, "/"), isHTTP: true, cache: cache, down: err,
				manifest: coldManifest{Version: npkVersion, Name: "not reachable"}}, nil
		}
		return p, err
	}
	shared := newColdLRU(int64(max(1, cacheMB)) << 20)
	if strings.Contains(root, ",") {
		parts := strings.Split(root, ",")
		parent := &coldPool{
			root:  root,
			cache: shared,
			manifest: coldManifest{
				Version: npkVersion,
				Name:    "multi-mount",
			},
		}
		for _, rawPart := range parts {
			part := strings.TrimSpace(rawPart)
			if part == "" {
				continue
			}
			child, err := open(part, shared)
			if err != nil {
				parent.Close()
				return nil, err
			}
			parent.mounts = append(parent.mounts, child)
		}
		if len(parent.mounts) == 0 {
			return nil, errors.New("cold manifest: empty mount list")
		}
		if len(parent.mounts) == 1 {
			return parent.mounts[0], nil
		}
		parent.sumUp()
		return parent, nil
	}
	return open(strings.TrimSpace(root), shared)
}

// sumUp fills in the manifest of several packs together.
func (p *coldPool) sumUp() {
	var names []string
	p.manifest = coldManifest{Version: npkVersion}
	for _, c := range p.mounts {
		p.isHTTP = p.isHTTP || c.isHTTP
		names = append(names, c.manifest.Name)
		p.manifest.NumShards += c.manifest.NumShards
		p.manifest.TotalEntries += c.manifest.TotalEntries
		p.manifest.TotalRawBytes += c.manifest.TotalRawBytes
		p.manifest.TotalPackBytes += c.manifest.TotalPackBytes
		if p.manifest.BlockSize == 0 {
			p.manifest.BlockSize = c.manifest.BlockSize
		}
	}
	p.manifest.Name = strings.Join(names, "+")
}

// isDown says whether any pack is still missing.
func (p *coldPool) isDown() bool {
	return p.down != nil || slices.ContainsFunc(p.mounts, (*coldPool).isDown)
}

// remount tries the missing packs once more. It gives a new pool that shares the open packs with p,
// since readers may be using p; nil if nothing changed.
func (p *coldPool) remount() *coldPool {
	if p.down != nil {
		if c, err := openSingleColdPool(p.root, p.cache); err == nil {
			return c
		}
		return nil
	}
	next := &coldPool{root: p.root, cache: p.cache, mounts: slices.Clone(p.mounts)}
	changed := false
	for i, c := range p.mounts {
		if c.down != nil {
			if c = c.remount(); c != nil {
				next.mounts[i], changed = c, true
			}
		}
	}
	if !changed {
		return nil
	}
	next.sumUp()
	return next
}

func openSingleColdPool(root string, cache *coldLRU) (*coldPool, error) {
	isHTTP := strings.HasPrefix(root, "http://") || strings.HasPrefix(root, "https://")
	var raw []byte
	var err error
	if isHTTP {
		u := strings.TrimRight(root, "/") + "/manifest.json"
		resp, e := coldHTTP.Get(u)
		if e != nil {
			return nil, fmt.Errorf("%w: %s: %w", errColdDown, u, e)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			return nil, fmt.Errorf("%w: %s: status %d", errColdDown, u, resp.StatusCode)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("cold manifest %s: status %d", u, resp.StatusCode)
		}
		if raw, err = io.ReadAll(io.LimitReader(resp.Body, 64<<20)); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", errColdDown, u, err)
		}
	} else {
		raw, err = os.ReadFile(filepath.Join(root, "manifest.json"))
	}
	if err != nil {
		return nil, err
	}
	var m coldManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("cold manifest json: %w", err)
	}
	if (m.Version != 1 && m.Version != npkVersion) || (m.NumShards <= 0 && len(m.Collections) == 0) {
		return nil, fmt.Errorf("cold manifest: unsupported version %d or empty shards", m.Version)
	}
	p := &coldPool{
		root:     strings.TrimRight(root, "/"),
		isHTTP:   isHTTP,
		manifest: m,
		cache:    cache,
	}
	if len(m.Collections) > 0 {
		for _, col := range m.Collections {
			if col.NumShards <= 0 {
				continue
			}
			subRoot := p.root
			if col.Root != "" {
				if isHTTP {
					subRoot = p.root + "/" + strings.Trim(col.Root, "/")
				} else if filepath.IsAbs(col.Root) {
					subRoot = col.Root
				} else {
					subRoot = filepath.Join(p.root, col.Root)
				}
			}
			shs := make([]*coldShard, col.NumShards)
			for _, info := range col.Shards {
				if info.ID >= 0 && info.ID < col.NumShards {
					infoCopy := info
					if col.Root != "" {
						infoCopy.File = strings.Trim(col.Root, "/") + "/" + info.File
					}
					shs[info.ID] = &coldShard{info: infoCopy, pool: p}
				}
			}
			_ = subRoot
			p.subs = append(p.subs, coldSubPool{prefix: strings.ToLower(col.Prefix), root: subRoot, shards: shs})
		}
		slices.SortFunc(p.subs, func(a, b coldSubPool) int { return len(b.prefix) - len(a.prefix) })
	} else {
		p.shards = make([]*coldShard, m.NumShards)
		for _, info := range m.Shards {
			if info.ID >= 0 && info.ID < m.NumShards {
				p.shards[info.ID] = &coldShard{info: info, pool: p}
			}
		}
	}
	return p, nil
}

func (sh *coldShard) close() {
	if sh == nil {
		return
	}
	sh.mu.Lock()
	src, dec := sh.src, sh.dec
	sh.src, sh.dec, sh.opened = nil, nil, false
	sh.mu.Unlock()
	if src != nil {
		src.Close()
	}
	if dec != nil {
		dec.Close()
	}
}

func (p *coldPool) Close() {
	for _, m := range p.mounts {
		m.Close()
	}
	for _, sh := range p.shards {
		sh.close()
	}
	for _, sub := range p.subs {
		for _, sh := range sub.shards {
			sh.close()
		}
	}
}

func (sh *coldShard) openOnce(ctx context.Context) (rangeSource, npkHeader, []uint64, *zstd.Decoder, error) {
	var src rangeSource
	if sh.pool.isHTTP {
		src = &httpRangeSource{
			url:   sh.pool.root + "/" + sh.info.File,
			reqs:  &sh.pool.httpReqs,
			bytes: &sh.pool.httpBytes,
		}
	} else {
		f, err := os.Open(filepath.Join(sh.pool.root, sh.info.File))
		if err != nil {
			return nil, npkHeader{}, nil, nil, err
		}
		src = &fileRangeSource{f: f}
	}
	hbuf, err := src.ReadRange(ctx, 0, npkHeaderSize)
	if err != nil || len(hbuf) < npkHeaderSize {
		src.Close()
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, npkHeader{}, nil, nil, fmt.Errorf("shard %d header read: %w", sh.info.ID, err)
	}
	if string(hbuf[0:4]) != npkMagic {
		src.Close()
		return nil, npkHeader{}, nil, nil, fmt.Errorf("shard %d: bad magic %q", sh.info.ID, string(hbuf[0:4]))
	}
	hdr := npkHeader{
		Version:           binary.LittleEndian.Uint32(hbuf[4:8]),
		BlockSize:         binary.LittleEndian.Uint32(hbuf[8:12]),
		CoarseStride:      binary.LittleEndian.Uint32(hbuf[12:16]),
		NumEntries:        binary.LittleEndian.Uint64(hbuf[16:24]),
		NumBlocks:         binary.LittleEndian.Uint64(hbuf[24:32]),
		DictOffset:        binary.LittleEndian.Uint64(hbuf[32:40]),
		DictLen:           binary.LittleEndian.Uint32(hbuf[40:44]),
		CoarseCount:       binary.LittleEndian.Uint32(hbuf[44:48]),
		IndexOffset:       binary.LittleEndian.Uint64(hbuf[48:56]),
		BlocksTableOffset: binary.LittleEndian.Uint64(hbuf[56:64]),
	}
	// Read dict + coarse index together in one single range read.
	metaLen := int(hdr.DictLen) + int(hdr.CoarseCount)*8
	var dictBytes []byte
	var coarse []uint64
	if metaLen > 0 {
		mbuf, err := src.ReadRange(ctx, int64(hdr.DictOffset), metaLen)
		if err != nil || len(mbuf) < metaLen {
			src.Close()
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return nil, npkHeader{}, nil, nil, fmt.Errorf("shard %d meta read: %w", sh.info.ID, err)
		}
		if hdr.DictLen > 0 {
			dictBytes = mbuf[:hdr.DictLen]
		}
		cbuf := mbuf[hdr.DictLen:]
		coarse = make([]uint64, hdr.CoarseCount)
		for i := range coarse {
			coarse[i] = binary.LittleEndian.Uint64(cbuf[i*8 : i*8+8])
		}
	}
	var opts []zstd.DOption
	if len(dictBytes) > 0 {
		opts = append(opts, zstd.WithDecoderDicts(dictBytes))
	}
	dec, err := zstd.NewReader(nil, opts...)
	if err != nil {
		src.Close()
		return nil, npkHeader{}, nil, nil, err
	}
	return src, hdr, coarse, dec, nil
}

func (sh *coldShard) ensureOpen(ctx context.Context) error {
	sh.mu.Lock()
	if sh.opened {
		sh.mu.Unlock()
		return nil
	}
	if sh.err != nil && time.Now().Before(sh.retryAt) {
		err := sh.err
		sh.mu.Unlock()
		return err
	}
	sh.mu.Unlock()

	src, hdr, coarse, dec, err := sh.openOnce(ctx)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.opened {
		if src != nil {
			src.Close()
		}
		if dec != nil {
			dec.Close()
		}
		return nil
	}
	if err != nil {
		// Do not poison retryAt when a short caller deadline (e.g. Elsewhere) canceled a slow read.
		if ctx == nil || ctx.Err() == nil {
			sh.err = err
			sh.retryAt = time.Now().Add(coldShardRetry)
		}
		return err
	}
	sh.src, sh.hdr, sh.coarse, sh.dec = src, hdr, coarse, dec
	sh.opened = true
	sh.err = nil
	return nil
}

func coldHash(folded string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(folded))
	return h.Sum64()
}

type indexHit struct {
	blockIdx   uint32
	inBlockIdx uint16
}

func (sh *coldShard) indexRecSize() int {
	if sh.hdr.Version >= 2 {
		return npkIndexRecV2
	}
	return npkIndexRecV1
}

func (sh *coldShard) readIndexLeaf(ctx context.Context, leaf int) ([]byte, error) {
	key := fmt.Sprintf("I:%s/%s:%d", sh.pool.root, sh.info.File, leaf)
	if v, ok := sh.pool.cache.get(key); ok {
		return v.([]byte), nil
	}
	recSz := uint64(sh.indexRecSize())
	stride := uint64(sh.hdr.CoarseStride)
	start := uint64(leaf) * stride
	if start >= sh.hdr.NumEntries {
		return nil, nil
	}
	count := min(stride, sh.hdr.NumEntries-start)
	off := int64(sh.hdr.IndexOffset + start*recSz)
	data, err := sh.src.ReadRange(ctx, off, int(count*recSz))
	if err != nil {
		return nil, err
	}
	sh.pool.cache.put(key, data, int64(len(data)))
	return data, nil
}

func (sh *coldShard) findHash(ctx context.Context, h uint64) ([]indexHit, error) {
	if err := sh.ensureOpen(ctx); err != nil || sh.hdr.NumEntries == 0 {
		return nil, err
	}
	recSz := sh.indexRecSize()
	// Binary search coarse index to find the first leaf that could contain h.
	leaf := sort.Search(len(sh.coarse), func(i int) bool { return sh.coarse[i] > h }) - 1
	if leaf < 0 {
		leaf = 0
	}
	var hits []indexHit
	for ; leaf < len(sh.coarse); leaf++ {
		if leaf > 0 && sh.coarse[leaf] > h {
			break
		}
		buf, err := sh.readIndexLeaf(ctx, leaf)
		if err != nil {
			return nil, err
		}
		n := len(buf) / recSz
		// Find first slot >= h inside this leaf.
		pos := sort.Search(n, func(i int) bool {
			return binary.LittleEndian.Uint64(buf[i*recSz:]) >= h
		})
		for ; pos < n; pos++ {
			off := pos * recSz
			kh := binary.LittleEndian.Uint64(buf[off:])
			if kh != h {
				return hits, nil
			}
			var bIdx uint32
			var inIdx uint16
			if recSz == npkIndexRecV2 {
				bIdx = uint32(buf[off+8]) | uint32(buf[off+9])<<8 | uint32(buf[off+10])<<16
				inIdx = uint16(buf[off+11])
			} else {
				bIdx = binary.LittleEndian.Uint32(buf[off+8 : off+12])
				inIdx = binary.LittleEndian.Uint16(buf[off+12 : off+14])
			}
			hits = append(hits, indexHit{blockIdx: bIdx, inBlockIdx: inIdx})
		}
		// If we matched through the end of the leaf, continue into next leaf in case of collision span.
		if len(hits) == 0 {
			return nil, nil
		}
	}
	return hits, nil
}

func (sh *coldShard) readBlock(ctx context.Context, blockIdx uint32) ([]coldEntry, error) {
	key := fmt.Sprintf("B:%s/%s:%d", sh.pool.root, sh.info.File, blockIdx)
	if v, ok := sh.pool.cache.get(key); ok {
		return v.([]coldEntry), nil
	}
	// Read 4 KB block-table page (cached) to get (offset, compLen).
	recsPerPage := npkBlockPageBytes / npkBlockRecSize // 341
	btPage := int(blockIdx) / recsPerPage
	btKey := fmt.Sprintf("T:%s/%s:%d", sh.pool.root, sh.info.File, btPage)
	var btBuf []byte
	if v, ok := sh.pool.cache.get(btKey); ok {
		btBuf = v.([]byte)
	} else {
		startRec := uint64(btPage * recsPerPage)
		cnt := min(uint64(recsPerPage), sh.hdr.NumBlocks-startRec)
		var err error
		btBuf, err = sh.src.ReadRange(ctx, int64(sh.hdr.BlocksTableOffset+startRec*npkBlockRecSize), int(cnt*npkBlockRecSize))
		if err != nil {
			return nil, err
		}
		sh.pool.cache.put(btKey, btBuf, int64(len(btBuf)))
	}
	inPage := (int(blockIdx) % recsPerPage) * npkBlockRecSize
	if inPage+npkBlockRecSize > len(btBuf) {
		return nil, fmt.Errorf("shard %d block %d out of table bounds", sh.info.ID, blockIdx)
	}
	bOff := binary.LittleEndian.Uint64(btBuf[inPage : inPage+8])
	bLen := binary.LittleEndian.Uint32(btBuf[inPage+8 : inPage+12])

	comp, err := sh.src.ReadRange(ctx, int64(bOff), int(bLen))
	if err != nil {
		return nil, err
	}
	select {
	case coldUnpack <- struct{}{}:
		defer func() { <-coldUnpack }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if v, ok := sh.pool.cache.get(key); ok { // another reader has just unpacked it
		return v.([]coldEntry), nil
	}
	raw, err := sh.dec.DecodeAll(comp, nil)
	if err != nil {
		return nil, fmt.Errorf("shard %d block %d zstd: %w", sh.info.ID, blockIdx, err)
	}
	entries, err := decodeColdBlock(raw)
	if err != nil {
		return nil, err
	}
	sh.pool.cache.put(key, entries, int64(len(raw))+int64(len(entries)*32))
	return entries, nil
}

func (p *coldPool) shardFor(folded string, h uint64) (*coldShard, int) {
	if len(p.subs) > 0 {
		for _, sub := range p.subs {
			if sub.prefix == "" || strings.HasPrefix(folded, sub.prefix) {
				sid := int(h % uint64(len(sub.shards)))
				return sub.shards[sid], sid
			}
		}
		return nil, -1
	}
	if len(p.shards) == 0 {
		return nil, -1
	}
	sid := int(h % uint64(len(p.shards)))
	return p.shards[sid], sid
}

// getCached resolves title strictly from already-open shards and in-memory LRU cache (zero network I/O).
func (p *coldPool) getCached(title string) (coldEntry, bool) {
	f := fold(title)
	if f == "" {
		return coldEntry{}, false
	}
	h := coldHash(f)
	sh, _ := p.shardFor(f, h)
	if sh == nil {
		return coldEntry{}, false
	}
	sh.mu.Lock()
	opened := sh.opened
	sh.mu.Unlock()
	if !opened || sh.hdr.NumEntries == 0 {
		return coldEntry{}, false
	}
	recSz := sh.indexRecSize()
	leaf := sort.Search(len(sh.coarse), func(i int) bool { return sh.coarse[i] > h }) - 1
	if leaf < 0 {
		leaf = 0
	}
	for ; leaf < len(sh.coarse); leaf++ {
		if leaf > 0 && sh.coarse[leaf] > h {
			break
		}
		key := fmt.Sprintf("I:%s/%s:%d", sh.pool.root, sh.info.File, leaf)
		v, ok := sh.pool.cache.get(key)
		if !ok {
			return coldEntry{}, false
		}
		buf := v.([]byte)
		n := len(buf) / recSz
		pos := sort.Search(n, func(i int) bool {
			return binary.LittleEndian.Uint64(buf[i*recSz:]) >= h
		})
		for ; pos < n; pos++ {
			off := pos * recSz
			if binary.LittleEndian.Uint64(buf[off:]) != h {
				return coldEntry{}, false
			}
			var bIdx uint32
			var inIdx uint16
			if recSz == npkIndexRecV2 {
				bIdx = uint32(buf[off+8]) | uint32(buf[off+9])<<8 | uint32(buf[off+10])<<16
				inIdx = uint16(buf[off+11])
			} else {
				bIdx = binary.LittleEndian.Uint32(buf[off+8 : off+12])
				inIdx = binary.LittleEndian.Uint16(buf[off+12 : off+14])
			}
			bKey := fmt.Sprintf("B:%s/%s:%d", sh.pool.root, sh.info.File, bIdx)
			if bv, bok := sh.pool.cache.get(bKey); bok {
				entries := bv.([]coldEntry)
				if int(inIdx) < len(entries) && fold(entries[inIdx].Title) == f {
					return entries[inIdx], true
				}
			}
		}
	}
	return coldEntry{}, false
}

// prepareSave checks whether title exists in any mounted pack and returns its canonical title and text.
// With needRemote (published subwikis) an unreachable remote pack is an error to report. For other
// pages a remote pack that is not in the cache gets only coldEditWait.
func (p *coldPool) prepareSave(title string, needRemote bool) (canonical, text string, found bool, err error) {
	ctx := context.Background()
	if !needRemote {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, coldEditWait)
		defer cancel()
	}
	return p.prepareSaveCtx(ctx, title)
}

func (p *coldPool) prepareSaveCtx(ctx context.Context, title string) (string, string, bool, error) {
	if len(p.mounts) > 0 {
		var firstErr error
		for _, remote := range []bool{false, true} { // local packs first
			for _, m := range p.mounts {
				if m.isHTTP != remote {
					continue
				}
				canon, text, ok, err := m.prepareSaveCtx(ctx, title)
				if ok {
					return canon, text, true, nil
				}
				if err != nil && firstErr == nil {
					firstErr = err
				}
			}
		}
		return "", "", false, firstErr
	}
	if e, ok := p.getCached(title); ok {
		return e.Title, e.Text, true, nil
	}
	e, _, ok, err := p.GetCtx(ctx, title)
	if err != nil || !ok {
		return "", "", false, err
	}
	return e.Title, e.Text, true, nil
}

func (p *coldPool) Get(title string) (coldEntry, int, bool, error) {
	return p.GetCtx(context.Background(), title)
}

func (p *coldPool) GetCtx(ctx context.Context, title string) (coldEntry, int, bool, error) {
	p.lookups.Add(1)
	if len(p.mounts) > 0 {
		var firstErr error
		for _, m := range p.mounts {
			e, sid, ok, err := m.GetCtx(ctx, title)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if ok {
				p.hits.Add(1)
				return e, sid, true, nil
			}
		}
		p.misses.Add(1)
		return coldEntry{}, -1, false, firstErr
	}
	if p.down != nil {
		return coldEntry{}, -1, false, p.down
	}
	f := fold(title)
	if f == "" {
		p.misses.Add(1)
		return coldEntry{}, -1, false, nil
	}
	h := coldHash(f)
	sh, sid := p.shardFor(f, h)
	if sh == nil {
		p.misses.Add(1)
		return coldEntry{}, -1, false, nil
	}
	hits, err := sh.findHash(ctx, h)
	if err != nil || len(hits) == 0 {
		p.misses.Add(1)
		return coldEntry{}, sid, false, err
	}
	for _, hit := range hits {
		entries, err := sh.readBlock(ctx, hit.blockIdx)
		if err != nil {
			return coldEntry{}, sid, false, err
		}
		if int(hit.inBlockIdx) < len(entries) && fold(entries[hit.inBlockIdx].Title) == f {
			p.hits.Add(1)
			return entries[hit.inBlockIdx], sid, true, nil
		}
	}
	p.misses.Add(1)
	return coldEntry{}, sid, false, nil
}

// GetAll returns matching raw texts from every mounted pack (for merging d:concordance/<topic> across packs).
func (p *coldPool) GetAll(title string) []string {
	raws, _ := p.GetAllCtx(context.Background(), title, true)
	return raws
}

// GetAllCtx returns matching raw texts from mounted packs, skipping remote HTTP packs when includeRemote is false.
func (p *coldPool) GetAllCtx(ctx context.Context, title string, includeRemote bool) ([]string, error) {
	if len(p.mounts) > 0 {
		var out []string
		var firstErr error
		for _, m := range p.mounts {
			if m.isHTTP && !includeRemote {
				continue
			}
			got, err := m.GetAllCtx(ctx, title, includeRemote)
			if err != nil && firstErr == nil {
				firstErr = err
			}
			out = append(out, got...)
		}
		return out, firstErr
	}
	if p.isHTTP && !includeRemote {
		return nil, nil
	}
	e, _, ok, err := p.GetCtx(ctx, title)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return []string{e.Text}, nil
}

func (p *coldPool) Has(folded string) (bool, error) {
	return p.HasCtx(context.Background(), folded)
}

func (p *coldPool) HasCtx(ctx context.Context, folded string) (bool, error) {
	if folded == "" {
		return false, nil
	}
	if len(p.mounts) > 0 {
		for _, m := range p.mounts {
			ok, err := m.HasCtx(ctx, folded)
			if err != nil || ok {
				return ok, err
			}
		}
		return false, nil
	}
	if p.down != nil {
		return false, p.down
	}
	h := coldHash(folded)
	sh, _ := p.shardFor(folded, h)
	if sh == nil {
		return false, nil
	}
	hits, err := sh.findHash(ctx, h)
	return len(hits) > 0, err
}

func (p *coldPool) totalHTTPReqs() int64 {
	n := p.httpReqs.Load()
	for _, m := range p.mounts {
		n += m.totalHTTPReqs()
	}
	return n
}

func (p *coldPool) totalHTTPBytes() int64 {
	n := p.httpBytes.Load()
	for _, m := range p.mounts {
		n += m.totalHTTPBytes()
	}
	return n
}

// ---- Module hooks

func attachCold(s *Store, p *coldPool) {
	coldMu.Lock()
	coldByDB[s.w] = p
	coldMu.Unlock()
}

func getCold(s *Store) *coldPool {
	coldMu.RLock()
	p := coldByDB[s.w]
	coldMu.RUnlock()
	return p
}

func startCold(s *Store) error {
	if coldPathFlag == "" {
		return nil
	}
	p, err := openColdPools(coldPathFlag, coldCacheFlag, true)
	if err != nil {
		return fmt.Errorf("cold packs (%s): %w", coldPathFlag, err)
	}
	attachCold(s, p)
	if p.isDown() {
		go remountCold(s, p)
	}
	log.Printf("cold packs: mounted %q (%d shards, %d entries, %s)", p.manifest.Name, p.manifest.NumShards, p.manifest.TotalEntries, coldPathFlag)
	return nil
}

// remountCold tries until every pack is there, or the wiki stops.
func remountCold(s *Store, p *coldPool) {
	for p.isDown() {
		time.Sleep(coldMountRetry)
		if getCold(s) != p {
			return
		}
		next := p.remount()
		if next == nil {
			continue
		}
		coldMu.Lock()
		if coldByDB[s.w] != p { // stopped meanwhile
			coldMu.Unlock()
			next.Close()
			return
		}
		coldByDB[s.w] = next
		coldMu.Unlock()
		p = next
		log.Printf("cold packs: now mounted %q (%d entries)", p.manifest.Name, p.manifest.TotalEntries)
	}
}

func stopCold(s *Store) {
	coldMu.Lock()
	p := coldByDB[s.w]
	delete(coldByDB, s.w)
	coldMu.Unlock()
	if p != nil {
		p.Close()
	}
}

func coldExist(s *Store, names []string, have map[string]bool) error {
	p := getCold(s)
	// Skip synchronous per-link HTTP Range fan-out on remote buckets (fast local NVMe checks always run).
	if p == nil || p.isHTTP {
		return nil
	}
	var cand []string
	for _, nm := range names {
		if have[nm] {
			continue
		}
		if ok, err := p.Has(nm); err == nil && ok {
			cand = append(cand, nm)
		}
	}
	if len(cand) == 0 {
		return nil
	}
	// Never mark a moderator-deleted tombstone as existing.
	deleted := map[string]bool{}
	for len(cand) > 0 {
		n := min(len(cand), 512)
		in, args := listed(cand[:n])
		rows, err := s.r.Query(`select n.name from names n join pages p on p.name=n.id where p.deleted=1 and n.name in (`+in+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var x string
			rows.Scan(&x)
			deleted[x] = true
		}
		rows.Close()
		for _, nm := range cand[:n] {
			if !deleted[nm] {
				have[nm] = true
			}
		}
		cand = cand[n:]
	}
	return nil
}

// coldConcEntry mirrors the JSON payload stored at d:concordance/<folded_topic> by build_concordance_pack.py.
type coldConcEntry struct {
	Topic     string           `json:"topic"`
	Canonical string           `json:"canonical"`
	Mode      string           `json:"mode"`
	Sources   []coldConcSource `json:"sources"`
}

type coldConcSource struct {
	Subwiki  string  `json:"subwiki"`
	Title    string  `json:"title"`
	Bare     string  `json:"bare"`
	Lang     string  `json:"lang"`
	License  string  `json:"license"`
	Bytes    int     `json:"bytes"`
	Salience float64 `json:"salience"`
	Date     string  `json:"date"`
	Brief    string  `json:"brief"`
}

// compatibleLicense computes the most restrictive compatible license across combined open sources.
func compatibleLicense(licenses []string) string {
	var hasNC, hasSA4, hasSA3, hasGFDL, hasBY, hasPermissive bool
	for _, raw := range licenses {
		l := strings.ToUpper(strings.TrimSpace(raw))
		switch {
		case strings.Contains(l, "NC"):
			hasNC = true
		case strings.Contains(l, "CC-BY-SA-4"):
			hasSA4 = true
		case strings.Contains(l, "CC-BY-SA-3") || strings.Contains(l, "CC-BY-SA"):
			hasSA3 = true
		case strings.Contains(l, "GFDL"):
			hasGFDL = true
		case strings.Contains(l, "CC-BY"):
			hasBY = true
		case l == "CC0-1.0" || l == "CC0" || l == "MIT" || strings.Contains(l, "PUBLIC DOMAIN") || strings.HasPrefix(l, "PD"):
			hasPermissive = true
		}
	}
	switch {
	case hasNC:
		return "CC-BY-NC-SA-4.0"
	case hasSA4 || (hasSA3 && hasGFDL):
		return "CC-BY-SA-4.0"
	case hasSA3:
		return "CC-BY-SA-3.0"
	case hasGFDL:
		return "GFDL-1.3"
	case hasBY:
		return "CC-BY-4.0"
	case hasPermissive:
		return "CC0-1.0"
	default:
		return ""
	}
}

func frontmatterField(head, key string) string {
	want := strings.ToLower(key) + ":"
	for _, ln := range strings.Split(head, "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(strings.ToLower(trim), want) {
			return strings.Trim(strings.TrimSpace(trim[len(want):]), `"'`)
		}
	}
	return ""
}

// seedColdEditProvenance adds derived_from: [<title>@<rev|cold>] (and compatible license if absent)
// when opening ?edit on an immutable cold page for Copy-on-Write promotion into Hot SQLite.
func seedColdEditProvenance(title, text string) string {
	head, body := split(text)
	if frontmatterField(head, "derived_from") != "" {
		return text
	}
	rev := frontmatterField(head, "source_rev")
	if rev == "" {
		rev = "cold"
	}
	derived := fmt.Sprintf("derived_from: [%s@%s]", title, rev)
	if head == "" {
		return "---\n" + derived + "\n---\n" + body
	}
	return "---\n" + strings.TrimRight(head, "\n") + "\n" + derived + "\n---\n" + body
}

// synthesizeConcordanceDraft builds an editable Hot synthesis starter from a cold d:concordance/<topic> entry.
func synthesizeConcordanceDraft(title string, conc coldConcEntry) string {
	var derived []string
	var lics []string
	var transclusions []string
	for _, src := range conc.Sources {
		if strings.Contains(strings.ToUpper(src.License), "NC") {
			continue // keep Tier-2 NC out of default Tier-1 synthesis drafts
		}
		ref := src.Date
		if ref == "" {
			ref = "cold"
		}
		derived = append(derived, fmt.Sprintf("%s@%s", src.Title, ref))
		if src.License != "" {
			lics = append(lics, src.License)
		}
		transclusions = append(transclusions, fmt.Sprintf("![[%s]]", src.Title))
		if len(derived) >= 8 {
			break
		}
	}
	if len(derived) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("---\n")
	sb.WriteString("derived_from: [" + strings.Join(derived, ", ") + "]\n")
	if lic := compatibleLicense(lics); lic != "" {
		sb.WriteString("license: " + lic + "\n")
	}
	sb.WriteString("---\n")
	canon := conc.Canonical
	if canon == "" {
		canon = title
	}
	sb.WriteString("# " + canon + "\n\n")
	for _, tr := range transclusions {
		sb.WriteString(tr + "\n\n")
	}
	return sb.String()
}

func coldMissing(s *Server, w http.ResponseWriter, r *http.Request, title string) bool {
	pool := getCold(s.Store)
	if pool == nil {
		return false
	}
	q := r.URL.Query()
	ctx := r.Context()
	if q.Has("edit") {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, coldEditWait)
		defer cancel()
	}
	entry, sid, ok, err := pool.GetCtx(ctx, title)
	// A pack that is down keeps nobody from writing a new page. In a published subwiki the pack has to say
	// whether there is such a page, so nothing can be saved there without it.
	if err != nil && q.Has("edit") && s.user(r) == nil {
		http.Redirect(w, r, "/s/login?next="+url.QueryEscape(r.URL.EscapedPath()+"?edit"), http.StatusSeeOther)
		return true
	}
	if err != nil && q.Has("edit") && !needColdBeforeSave(s.Store, title) {
		log.Printf("cold lookup %q: %v", title, err)
		p := &Page{Title: title, Text: startText(s.Store, title)}
		s.html(w, r, "edit", title, map[string]any{"P": p, "Base": int64(0), "ColdDown": true})
		return true
	}
	if err != nil {
		log.Printf("cold lookup %q: %v", title, err)
		http.Error(w, "The archive holding this page is temporarily unavailable. Please try again in a moment.", http.StatusServiceUnavailable)
		return true
	}
	if !ok {
		// On explicit ?edit of a bare topic, pre-populate a Copy-on-Write synthesis draft merged across all mounted packs.
		if q.Has("edit") && !strings.Contains(title, "/") {
			raws, gerr := pool.GetAllCtx(ctx, "d:concordance/"+fold(title), true)
			if gerr != nil && len(raws) == 0 {
				log.Printf("cold concordance %q: %v", title, gerr)
				return false // a new page, without a draft from the archive
			}
			if len(raws) > 0 {
				var merged coldConcEntry
				seen := map[string]bool{}
				for _, raw := range raws {
					var c coldConcEntry
					if json.Unmarshal([]byte(raw), &c) != nil {
						continue
					}
					if merged.Topic == "" {
						merged.Topic = c.Topic
					}
					if merged.Canonical == "" {
						merged.Canonical = c.Canonical
					}
					for _, src := range c.Sources {
						k := fold(src.Title)
						if k == "" || seen[k] {
							continue
						}
						seen[k] = true
						merged.Sources = append(merged.Sources, src)
					}
				}
				if draft := synthesizeConcordanceDraft(title, merged); draft != "" {
					u := s.user(r)
					if u == nil {
						next := r.URL.EscapedPath() + "?edit"
						http.Redirect(w, r, "/s/login?next="+url.QueryEscape(next), http.StatusSeeOther)
						return true
					}
					p := &Page{Title: title, Text: draft}
					s.html(w, r, "edit", p.Title, map[string]any{"P": p, "Base": int64(0), "Cold": true, "ColdShard": 0})
					return true
				}
			}
		}
		return false
	}
	if clean := pageURL(entry.Title); clean != pageURL(title) && !q.Has("raw") {
		if r.URL.RawQuery != "" {
			clean += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, clean, http.StatusFound)
		return true
	}
	w.Header().Set("X-Naiad-Tier", "cold")
	w.Header().Set("X-Naiad-Shard", strconv.Itoa(sid))

	p := &Page{Title: entry.Title, Text: entry.Text}
	u := s.user(r)

	switch {
	case q.Has("raw"):
		w.Header().Set("ETag", `"0"`)
		w.Header().Set("Cache-Control", coldCacheControl)
		if r.Header.Get("If-None-Match") == `"0"` {
			w.WriteHeader(http.StatusNotModified)
			return true
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, p.Text)
		return true
	case q.Has("brief"):
		first, source := brief(p.Text)
		w.Header().Set("Cache-Control", coldCacheControl)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "%s\n%s\n\n%s\n", p.Title, first, source)
		return true
	case q.Has("edit"):
		if u == nil {
			next := r.URL.EscapedPath() + "?edit"
			http.Redirect(w, r, "/s/login?next="+url.QueryEscape(next), http.StatusSeeOther)
			return true
		}
		editPage := &Page{Title: p.Title, Text: seedColdEditProvenance(p.Title, p.Text)}
		s.html(w, r, "edit", editPage.Title, map[string]any{"P": editPage, "Base": int64(0), "Cold": true, "ColdShard": sid})
		return true
	case q.Has("history"):
		s.html(w, r, "history", "History: "+p.Title, map[string]any{"P": p, "Rows": nil, "Cold": true, "ColdShard": sid})
		return true
	default:
		if u == nil {
			w.Header().Set("Cache-Control", coldCacheControl)
		}
		_, pageBody := split(p.Text)
		body, err := s.on(p.Title).render(laidOut(s, p))
		if err != nil {
			fail(w, err)
			return true
		}
		back, _, err := s.linked(p, 0, 1)
		if err != nil {
			fail(w, err)
			return true
		}
		s.html(w, r, "view", p.Title, map[string]any{
			"P":         p,
			"Body":      body,
			"Tags":      tagsOf(p.Text),
			"Back":      back,
			"Missing":   false,
			"Old":       false,
			"Rev":       int64(0),
			"Heading":   !strings.HasPrefix(strings.TrimLeft(pageBody, " \t\r\n"), "# "),
			"Cold":      true,
			"ColdShard": sid,
			"ColdPack":  pool.manifest.Name,
		})
		return true
	}
}

func coldRoutes(s *Server, m *http.ServeMux) {
	m.HandleFunc("GET /s/cold", func(w http.ResponseWriter, r *http.Request) {
		p := getCold(s.Store)
		data := map[string]any{"Mounted": p != nil}
		if p != nil {
			ratio := 0.0
			if p.manifest.TotalRawBytes > 0 {
				ratio = float64(p.manifest.TotalPackBytes) / float64(p.manifest.TotalRawBytes)
			}
			data["Manifest"] = p.manifest
			if u := s.user(r); u != nil && u.Moderator { // an address can hold a key
				data["Root"] = p.root
			}
			data["IsHTTP"] = p.isHTTP
			data["Ratio"] = fmt.Sprintf("%.2f%%", ratio*100)
			data["Lookups"] = p.lookups.Load()
			data["Hits"] = p.hits.Load()
			data["Misses"] = p.misses.Load()
			data["HTTPReqs"] = p.totalHTTPReqs()
			data["HTTPBytes"] = p.totalHTTPBytes()
		}
		s.html(w, r, "cold", "Cold packs", data)
	})
	m.HandleFunc("GET /s/cold/stats", func(w http.ResponseWriter, r *http.Request) {
		p := getCold(s.Store)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if p == nil {
			io.WriteString(w, `{"mounted":false}`+"\n")
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"mounted":    true,
			"is_http":    p.isHTTP,
			"manifest":   p.manifest,
			"lookups":    p.lookups.Load(),
			"hits":       p.hits.Load(),
			"misses":     p.misses.Load(),
			"http_reqs":  p.totalHTTPReqs(),
			"http_bytes": p.totalHTTPBytes(),
		})
	})
	m.HandleFunc("GET /s/cold/lookup", func(w http.ResponseWriter, r *http.Request) {
		title := r.URL.Query().Get("title")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if p, err := s.find(title); err == nil {
			if p.Deleted {
				json.NewEncoder(w).Encode(map[string]any{"found": false})
				return
			}
			txt, _, _ := s.text(p.Rev)
			json.NewEncoder(w).Encode(map[string]any{"found": true, "tier": "hot", "title": p.Title, "rev": p.Rev, "text": txt})
			return
		}
		pool := getCold(s.Store)
		if pool == nil {
			json.NewEncoder(w).Encode(map[string]any{"found": false})
			return
		}
		entry, sid, ok, err := pool.GetCtx(r.Context(), title)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if !ok {
			json.NewEncoder(w).Encode(map[string]any{"found": false})
			return
		}
		w.Header().Set("Cache-Control", coldCacheControl)
		json.NewEncoder(w).Encode(map[string]any{"found": true, "tier": "cold", "shard": sid, "title": entry.Title, "text": entry.Text})
	})
}

// ---- Block encoding / decoding

func encodeColdBlock(entries []coldEntry) []byte {
	var buf bytes.Buffer
	var tmp [binary.MaxVarintLen64]byte
	binary.LittleEndian.PutUint16(tmp[:2], uint16(len(entries)))
	buf.Write(tmp[:2])
	for _, e := range entries {
		n := binary.PutUvarint(tmp[:], uint64(len(e.Title)))
		buf.Write(tmp[:n])
		buf.WriteString(e.Title)
		n = binary.PutUvarint(tmp[:], uint64(len(e.Text)))
		buf.Write(tmp[:n])
		buf.WriteString(e.Text)
	}
	return buf.Bytes()
}

func decodeColdBlock(raw []byte) ([]coldEntry, error) {
	if len(raw) < 2 {
		return nil, errors.New("cold block truncated")
	}
	cnt := int(binary.LittleEndian.Uint16(raw[:2]))
	pos := 2
	out := make([]coldEntry, cnt)
	for i := range cnt {
		tl, n := binary.Uvarint(raw[pos:])
		if n <= 0 || pos+n+int(tl) > len(raw) {
			return nil, errors.New("cold block corrupt title")
		}
		pos += n
		title := string(raw[pos : pos+int(tl)])
		pos += int(tl)
		bl, n := binary.Uvarint(raw[pos:])
		if n <= 0 || pos+n+int(bl) > len(raw) {
			return nil, errors.New("cold block corrupt body")
		}
		pos += n
		text := string(raw[pos : pos+int(bl)])
		pos += int(bl)
		out[i] = coldEntry{Title: title, Text: text}
	}
	return out, nil
}

// ---- Out-of-core parallel NPK shard builder

type coldBuildOpts struct {
	Input     string
	OutDir    string
	Name      string
	NumShards int
	BlockSize int
	DictBytes int
	Workers   int
	Level     string
}

func parseZstdLevel(s string) (zstd.EncoderLevel, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "default":
		return zstd.SpeedDefault, nil
	case "fast":
		return zstd.SpeedFastest, nil
	case "better":
		return zstd.SpeedBetterCompression, nil
	case "best":
		return zstd.SpeedBestCompression, nil
	default:
		return zstd.SpeedDefault, fmt.Errorf("unknown zstd level %q (want fast|default|better|best)", s)
	}
}

func buildColdPacks(opts coldBuildOpts) (*coldManifest, error) {
	if opts.NumShards <= 0 {
		opts.NumShards = 16
	}
	if opts.BlockSize <= 0 {
		opts.BlockSize = npkDefaultBlock
	}
	if opts.BlockSize > 255 {
		return nil, fmt.Errorf("block size %d exceeds NPK2 max 255", opts.BlockSize)
	}
	if _, err := parseZstdLevel(opts.Level); err != nil {
		return nil, err
	}
	if opts.Workers <= 0 {
		opts.Workers = runtime.NumCPU()
	}
	if opts.Name == "" {
		opts.Name = filepath.Base(opts.OutDir)
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return nil, err
	}
	spoolDir, err := os.MkdirTemp(opts.OutDir, ".spool-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(spoolDir)

	// Phase 1: stream input into N temporary binary spool files (constant RAM).
	spools := make([]*os.File, opts.NumShards)
	bufs := make([]*bufio.Writer, opts.NumShards)
	for i := range opts.NumShards {
		f, err := os.Create(filepath.Join(spoolDir, fmt.Sprintf("%04d.spool", i)))
		if err != nil {
			return nil, err
		}
		spools[i] = f
		bufs[i] = bufio.NewWriterSize(f, 64<<10)
	}
	var totalRaw atomic.Uint64
	var skipped atomic.Uint64
	var hdrBuf [16]byte
	writeSpool := func(title, text string) error {
		title, text = cleanTitle(title), tidy(text)
		if !validTitle(title) || tooLarge(text) != nil {
			skipped.Add(1)
			return nil
		}
		h := coldHash(fold(title))
		sid := int(h % uint64(opts.NumShards))
		bw := bufs[sid]
		binary.LittleEndian.PutUint64(hdrBuf[0:8], h)
		binary.LittleEndian.PutUint32(hdrBuf[8:12], uint32(len(title)))
		binary.LittleEndian.PutUint32(hdrBuf[12:16], uint32(len(text)))
		if _, err := bw.Write(hdrBuf[:]); err != nil {
			return err
		}
		if _, err := bw.WriteString(title); err != nil {
			return err
		}
		if _, err := bw.WriteString(text); err != nil {
			return err
		}
		totalRaw.Add(uint64(len(title) + len(text)))
		return nil
	}

	if err := streamColdInput(opts.Input, writeSpool); err != nil {
		for _, f := range spools {
			f.Close()
		}
		return nil, err
	}
	for i := range opts.NumShards {
		if err := bufs[i].Flush(); err != nil {
			return nil, err
		}
		if err := spools[i].Close(); err != nil {
			return nil, err
		}
	}

	// Phase 2: build each shard in parallel across CPU workers.
	infos := make([]coldShardInfo, opts.NumShards)
	jobs := make(chan int, opts.NumShards)
	for i := range opts.NumShards {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error
	for range min(opts.Workers, opts.NumShards) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for sid := range jobs {
				spoolPath := filepath.Join(spoolDir, fmt.Sprintf("%04d.spool", sid))
				info, err := buildOneShard(sid, spoolPath, opts)
				if err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					errMu.Unlock()
					continue
				}
				infos[sid] = info
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	m := &coldManifest{
		Version:       npkVersion,
		Name:          opts.Name,
		NumShards:     opts.NumShards,
		TotalRawBytes: totalRaw.Load(),
		BlockSize:     opts.BlockSize,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		Shards:        infos,
	}
	for _, info := range infos {
		m.TotalEntries += info.Entries
		m.TotalPackBytes += info.Size
	}
	mb, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(opts.OutDir, "manifest.json"), append(mb, '\n'), 0o644); err != nil {
		return nil, err
	}
	return m, nil
}

func streamColdInput(input string, emit func(title, text string) error) error {
	if input == "-" {
		return streamJSONL(os.Stdin, emit)
	}
	st, err := os.Stat(input)
	if err != nil {
		return err
	}
	if st.IsDir() {
		return filepath.WalkDir(input, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
				return err
			}
			rel, _ := filepath.Rel(input, p)
			if strings.HasPrefix(rel, ".") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			title := strings.TrimSuffix(filepath.ToSlash(rel), ".md")
			if strings.HasPrefix(title, "d/") || strings.HasPrefix(title, "t/") {
				title = title[:1] + ":" + title[2:]
			} else if strings.HasPrefix(title, "w/") {
				title = title[2:]
			}
			return emit(title, string(b))
		})
	}
	f, err := os.Open(input)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(input, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		r = gz
	}
	return streamJSONL(r, emit)
}

func streamJSONL(r io.Reader, emit func(title, text string) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e coldEntry
		if err := json.Unmarshal(line, &e); err != nil {
			return err
		}
		if err := emit(e.Title, e.Text); err != nil {
			return err
		}
	}
	return sc.Err()
}

type spoolRec struct {
	hash  uint64
	title string
	text  string
}

func buildOneShard(sid int, spoolPath string, opts coldBuildOpts) (coldShardInfo, error) {
	f, err := os.Open(spoolPath)
	if err != nil {
		return coldShardInfo{}, err
	}
	br := bufio.NewReaderSize(f, 256<<10)
	var recs []spoolRec
	var recHdr [16]byte
	for {
		if _, err := io.ReadFull(br, recHdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			f.Close()
			return coldShardInfo{}, err
		}
		h := binary.LittleEndian.Uint64(recHdr[0:8])
		tl := binary.LittleEndian.Uint32(recHdr[8:12])
		bl := binary.LittleEndian.Uint32(recHdr[12:16])
		tb := make([]byte, tl)
		if _, err := io.ReadFull(br, tb); err != nil {
			f.Close()
			return coldShardInfo{}, err
		}
		bb := make([]byte, bl)
		if _, err := io.ReadFull(br, bb); err != nil {
			f.Close()
			return coldShardInfo{}, err
		}
		recs = append(recs, spoolRec{hash: h, title: string(tb), text: string(bb)})
	}
	f.Close()

	// Sort by hash (deduplicating identical folded titles, keeping the latest).
	slices.SortStableFunc(recs, func(a, b spoolRec) int {
		if a.hash < b.hash {
			return -1
		}
		if a.hash > b.hash {
			return 1
		}
		return strings.Compare(fold(a.title), fold(b.title))
	})
	if len(recs) > 1 {
		out := recs[:0]
		for i, r := range recs {
			if i+1 < len(recs) && recs[i+1].hash == r.hash && fold(recs[i+1].title) == fold(r.title) {
				continue
			}
			out = append(out, r)
		}
		recs = out
	}

	encLevel, err := parseZstdLevel(opts.Level)
	if err != nil {
		return coldShardInfo{}, err
	}

	// Train optional zstd dictionary only when the shard is large enough that dict overhead is negligible.
	var dictBytes []byte
	if opts.DictBytes > 0 && len(recs) >= 512 {
		sampleN := min(256, len(recs))
		step := max(1, len(recs)/sampleN)
		contents := make([][]byte, 0, sampleN)
		var hist bytes.Buffer
		for i := 0; i < len(recs) && len(contents) < sampleN; i += step {
			b := []byte(recs[i].title + "\n" + recs[i].text)
			contents = append(contents, b)
			if hist.Len() < opts.DictBytes {
				hist.Write(b)
			}
		}
		histBytes := hist.Bytes()
		if len(histBytes) > opts.DictBytes {
			histBytes = histBytes[:opts.DictBytes]
		}
		if d, err := zstd.BuildDict(zstd.BuildDictOptions{
			ID:         uint32(1000 + sid),
			Contents:   contents,
			History:    histBytes,
			CompatV155: true,
			Level:      encLevel,
		}); err == nil && len(d) > 0 {
			dictBytes = d
		}
	}

	var encOpts []zstd.EOption
	encOpts = append(encOpts, zstd.WithEncoderLevel(encLevel))
	if len(dictBytes) > 0 {
		encOpts = append(encOpts, zstd.WithEncoderDict(dictBytes))
	}
	enc, err := zstd.NewWriter(nil, encOpts...)
	if err != nil {
		return coldShardInfo{}, err
	}
	defer enc.Close()

	// Precompute fixed section offsets so compressed blocks stream straight to disk.
	var starts []int // the first entry of each block
	size := 0
	for j, r := range recs {
		n := len(r.title) + len(r.text)
		if len(starts) == 0 || j-starts[len(starts)-1] == opts.BlockSize || size+n > npkBlockBytes {
			starts, size = append(starts, j), 0
		}
		size += n
	}
	numBlocks := len(starts)
	if numBlocks > (1 << 24) {
		return coldShardInfo{}, fmt.Errorf("shard %d block count %d exceeds NPK2 24-bit limit", sid, numBlocks)
	}
	coarseCount := (len(recs) + npkDefaultCoarse - 1) / npkDefaultCoarse
	coarseBuf := make([]byte, coarseCount*8)
	for ci := range coarseCount {
		binary.LittleEndian.PutUint64(coarseBuf[ci*8:ci*8+8], recs[ci*npkDefaultCoarse].hash)
	}

	indexBuf := make([]byte, len(recs)*npkIndexRecV2)
	btBuf := make([]byte, numBlocks*npkBlockRecSize)

	dictOff := uint64(npkHeaderSize)
	coarseOff := dictOff + uint64(len(dictBytes))
	indexOff := coarseOff + uint64(len(coarseBuf))
	btOff := indexOff + uint64(len(indexBuf))
	dataOff := btOff + uint64(len(btBuf))

	blkPath := filepath.Join(filepath.Dir(spoolPath), fmt.Sprintf("%04d.blk", sid))
	blkF, err := os.Create(blkPath)
	if err != nil {
		return coldShardInfo{}, err
	}
	defer os.Remove(blkPath)
	blkW := bufio.NewWriterSize(blkF, 256<<10)

	curOff := dataOff
	var compBuf []byte
	blkEntries := make([]coldEntry, 0, opts.BlockSize)
	for bi := range numBlocks {
		start, end := starts[bi], len(recs)
		if bi+1 < numBlocks {
			end = starts[bi+1]
		}
		blkEntries = blkEntries[:0]
		for j := start; j < end; j++ {
			blkEntries = append(blkEntries, coldEntry{Title: recs[j].title, Text: recs[j].text})
			off := j * npkIndexRecV2
			binary.LittleEndian.PutUint64(indexBuf[off:off+8], recs[j].hash)
			indexBuf[off+8] = byte(bi)
			indexBuf[off+9] = byte(bi >> 8)
			indexBuf[off+10] = byte(bi >> 16)
			indexBuf[off+11] = byte(j - start)
		}
		compBuf = enc.EncodeAll(encodeColdBlock(blkEntries), compBuf[:0])
		if _, err := blkW.Write(compBuf); err != nil {
			blkF.Close()
			return coldShardInfo{}, err
		}
		binary.LittleEndian.PutUint64(btBuf[bi*npkBlockRecSize:bi*npkBlockRecSize+8], curOff)
		binary.LittleEndian.PutUint32(btBuf[bi*npkBlockRecSize+8:bi*npkBlockRecSize+12], uint32(len(compBuf)))
		curOff += uint64(len(compBuf))
	}
	if err := blkW.Flush(); err != nil {
		blkF.Close()
		return coldShardInfo{}, err
	}
	// Release entry strings before assembling the final shard file.
	numEntries := uint64(len(recs))
	recs = nil
	blkEntries = nil
	compBuf = nil

	if _, err := blkF.Seek(0, io.SeekStart); err != nil {
		blkF.Close()
		return coldShardInfo{}, err
	}

	var hdr [npkHeaderSize]byte
	copy(hdr[0:4], npkMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], npkVersion)
	binary.LittleEndian.PutUint32(hdr[8:12], uint32(opts.BlockSize))
	binary.LittleEndian.PutUint32(hdr[12:16], npkDefaultCoarse)
	binary.LittleEndian.PutUint64(hdr[16:24], numEntries)
	binary.LittleEndian.PutUint64(hdr[24:32], uint64(numBlocks))
	binary.LittleEndian.PutUint64(hdr[32:40], dictOff)
	binary.LittleEndian.PutUint32(hdr[40:44], uint32(len(dictBytes)))
	binary.LittleEndian.PutUint32(hdr[44:48], uint32(coarseCount))
	binary.LittleEndian.PutUint64(hdr[48:56], indexOff)
	binary.LittleEndian.PutUint64(hdr[56:64], btOff)

	fileName := fmt.Sprintf("shard-%04d.npk", sid)
	outPath := filepath.Join(opts.OutDir, fileName)
	outF, err := os.Create(outPath)
	if err != nil {
		blkF.Close()
		return coldShardInfo{}, err
	}
	hsum := sha256.New()
	mw := io.MultiWriter(outF, hsum)
	bw := bufio.NewWriterSize(mw, 256<<10)
	for _, chunk := range [][]byte{hdr[:], dictBytes, coarseBuf, indexBuf, btBuf} {
		if len(chunk) > 0 {
			if _, err := bw.Write(chunk); err != nil {
				blkF.Close()
				outF.Close()
				return coldShardInfo{}, err
			}
		}
	}
	if _, err := io.CopyBuffer(bw, blkF, make([]byte, 256<<10)); err != nil {
		blkF.Close()
		outF.Close()
		return coldShardInfo{}, err
	}
	blkF.Close()
	if err := bw.Flush(); err != nil {
		outF.Close()
		return coldShardInfo{}, err
	}
	if err := outF.Close(); err != nil {
		return coldShardInfo{}, err
	}
	return coldShardInfo{
		ID:      sid,
		File:    fileName,
		Entries: numEntries,
		Size:    curOff,
		SHA256:  hex.EncodeToString(hsum.Sum(nil)),
	}, nil
}

// ---- Early CLI subcommands (`naiad cold ...`)

func coldCLI(_, _ string, args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: naiad cold <build|get|stats|merge> [flags]")
		return errUsage
	}
	switch args[0] {
	case "build":
		fs := flag.NewFlagSet("cold build", flag.ContinueOnError)
		in := fs.String("in", "", "input .jsonl, .jsonl.gz, '-', or folder of .md files")
		out := fs.String("out", "", "output directory for shard-XXXX.npk + manifest.json")
		name := fs.String("name", "", "pack collection name")
		shards := fs.Int("shards", 16, "number of hash shards")
		block := fs.Int("block", npkDefaultBlock, "entries per solid zstd block (1..255)")
		dictB := fs.Int("dict", 32768, "zstd dictionary history bytes per shard (0 disables)")
		level := fs.String("level", "default", "zstd compression level (fast|default|better|best)")
		workers := fs.Int("workers", runtime.NumCPU(), "parallel shard builder workers")
		if err := fs.Parse(args[1:]); err != nil || *in == "" || *out == "" {
			fmt.Fprintln(os.Stderr, "usage: naiad cold build -in PATH -out DIR [-shards N] [-block 128] [-dict 32768] [-level default]")
			return errUsage
		}
		t0 := time.Now()
		m, err := buildColdPacks(coldBuildOpts{
			Input: *in, OutDir: *out, Name: *name,
			NumShards: *shards, BlockSize: *block, DictBytes: *dictB, Workers: *workers, Level: *level,
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return err
		}
		dt := time.Since(t0).Seconds()
		ratio := 0.0
		if m.TotalRawBytes > 0 {
			ratio = float64(m.TotalPackBytes) / float64(m.TotalRawBytes) * 100
		}
		fmt.Printf("built %d entries across %d shards in %.2fs (%.0f entries/s) — %.1f MB raw -> %.1f MB packs (%.1f%%, %.1f B/entry)\n",
			m.TotalEntries, m.NumShards, dt, float64(m.TotalEntries)/max(0.001, dt),
			float64(m.TotalRawBytes)/1e6, float64(m.TotalPackBytes)/1e6, ratio,
			float64(m.TotalPackBytes)/max(1, float64(m.TotalEntries)))
		return nil

	case "get":
		fs := flag.NewFlagSet("cold get", flag.ContinueOnError)
		packs := fs.String("packs", "", "pack directory or HTTP Range URL")
		if err := fs.Parse(args[1:]); err != nil || *packs == "" || fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "usage: naiad cold get -packs PATH_OR_URL TITLE")
			return errUsage
		}
		pool, err := openColdPool(*packs, 16)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return err
		}
		defer pool.Close()
		t0 := time.Now()
		entry, sid, ok, err := pool.Get(strings.Join(fs.Args(), " "))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return err
		}
		if !ok {
			fmt.Fprintln(os.Stderr, "not found")
			return errors.New("not found")
		}
		fmt.Fprintf(os.Stderr, "# shard=%d latency=%s http_reqs=%d http_bytes=%d\n", sid, time.Since(t0), pool.httpReqs.Load(), pool.httpBytes.Load())
		fmt.Print(entry.Text)
		return nil

	case "stats":
		fs := flag.NewFlagSet("cold stats", flag.ContinueOnError)
		packs := fs.String("packs", "", "pack directory or HTTP Range URL")
		if err := fs.Parse(args[1:]); err != nil || *packs == "" {
			fmt.Fprintln(os.Stderr, "usage: naiad cold stats -packs PATH_OR_URL")
			return errUsage
		}
		pool, err := openColdPool(*packs, 8)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return err
		}
		defer pool.Close()
		b, _ := json.MarshalIndent(pool.manifest, "", "  ")
		fmt.Println(string(b))
		return nil

	case "merge":
		fs := flag.NewFlagSet("cold merge", flag.ContinueOnError)
		out := fs.String("out", "", "output directory for merged manifest.json")
		name := fs.String("name", "newpedia-v0", "merged collection name")
		if err := fs.Parse(args[1:]); err != nil || *out == "" || fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "usage: naiad cold merge -out DIR PART_DIR ...")
			return errUsage
		}
		return mergeColdManifests(*out, *name, fs.Args())

	default:
		fmt.Fprintln(os.Stderr, "unknown cold command:", args[0])
		return errUsage
	}
}

func mergeColdManifests(outDir, name string, specs []string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	var merged coldManifest
	merged.Version = npkVersion
	merged.Name = name
	merged.CreatedAt = time.Now().UTC().Format(time.RFC3339)

	// Multi-collection prefix-routed merge when arguments use "prefix=dir" (e.g. "Work/=packs/openalex").
	if len(specs) > 0 && strings.Contains(specs[0], "=") {
		absOut, _ := filepath.Abs(outDir)
		for _, spec := range specs {
			prefix, dir, ok := strings.Cut(spec, "=")
			if !ok || dir == "" {
				return fmt.Errorf("invalid collection spec %q (want prefix=dir)", spec)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
			if err != nil {
				return err
			}
			var m coldManifest
			if err := json.Unmarshal(raw, &m); err != nil {
				return err
			}
			absDir, _ := filepath.Abs(dir)
			relRoot, err := filepath.Rel(absOut, absDir)
			if err != nil {
				relRoot = absDir
			}
			col := coldCollectionManifest{
				Name:           m.Name,
				Prefix:         strings.ToLower(prefix),
				Root:           filepath.ToSlash(relRoot),
				NumShards:      m.NumShards,
				TotalEntries:   m.TotalEntries,
				TotalRawBytes:  m.TotalRawBytes,
				TotalPackBytes: m.TotalPackBytes,
				BlockSize:      m.BlockSize,
				Shards:         m.Shards,
			}
			merged.Collections = append(merged.Collections, col)
			merged.NumShards += m.NumShards
			merged.TotalEntries += m.TotalEntries
			merged.TotalRawBytes += m.TotalRawBytes
			merged.TotalPackBytes += m.TotalPackBytes
		}
		b, _ := json.MarshalIndent(merged, "", "  ")
		return os.WriteFile(filepath.Join(outDir, "manifest.json"), append(b, '\n'), 0o644)
	}

	byID := map[int]coldShardInfo{}
	for _, d := range specs {
		raw, err := os.ReadFile(filepath.Join(d, "manifest.json"))
		if err != nil {
			return err
		}
		var m coldManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		if merged.NumShards == 0 {
			merged.NumShards = m.NumShards
			merged.BlockSize = m.BlockSize
		} else if m.NumShards != merged.NumShards {
			return fmt.Errorf("mismatched num_shards in %s: %d vs %d (use prefix=dir specs for multi-collection merge)", d, m.NumShards, merged.NumShards)
		}
		merged.TotalRawBytes += m.TotalRawBytes
		for _, sh := range m.Shards {
			if sh.Entries == 0 {
				continue
			}
			if _, exists := byID[sh.ID]; exists {
				return fmt.Errorf("overlapping shard ID %d in %s (use prefix=dir specs for independent collections)", sh.ID, d)
			}
			byID[sh.ID] = sh
		}
	}
	merged.Shards = make([]coldShardInfo, 0, len(byID))
	for id := range merged.NumShards {
		if sh, ok := byID[id]; ok {
			merged.Shards = append(merged.Shards, sh)
			merged.TotalEntries += sh.Entries
			merged.TotalPackBytes += sh.Size
		}
	}
	b, _ := json.MarshalIndent(merged, "", "  ")
	return os.WriteFile(filepath.Join(outDir, "manifest.json"), append(b, '\n'), 0o644)
}
