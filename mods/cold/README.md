# Cold packs (`cold`)

Sharded, read-only solid-block zstd+dictionary pack storage (`NPK2`, backward-compatible with `NPK1`) for billion-entry (`Ga`) wikis on Naiad, with transparent **Copy-on-Write (Materialize-on-Edit)** promotion into live SQLite.

## Usage

```sh
# Build sharded .npk packs from a JSONL/.jsonl.gz stream or Markdown directory
./naiad cold build -in entries.jsonl.gz -out ./packs -shards 64 -block 128 -level better

# Merge independent collections with different shard counts via prefix routing
./naiad cold merge -out ./packs -name newpedia-v0 Place/=./packs/geonames Book/=./packs/openlibrary

# Serve a live Naiad wiki backed by one or more comma-separated local or HTTP Range packs (R2 / S3 / HF)
./naiad -db hot.db -cold ./packs serve
./naiad -db hot.db -cold https://bucket.example.org/modern/,https://bucket.example.org/vintage/ -cold-cache 64 serve
```

## Semantics
- **Hot SQLite always wins:** edited pages and moderator deletions in SQLite shadow cold entries without touching immutable `.npk` shards.
- **The archive's text stays in the history:** the first edit of a cold page keeps the packed text as its first version, so undo and a clean-up after a vandal go back to it.
- **When a remote pack is down:** the wiki starts without it and tries again every 15 seconds; its pages answer 503, and new pages can still be written.
- **Not in search:** cold pages are found by address, link and topic, not by the full-text search.
- **Copy-on-Write & synthesis:** opening `?edit` on a cold page seeds `derived_from:` provenance and lets users correct existing cold pages even inside `kind: published` subwikis (while nonexistent titles stay refused). Opening `?edit` on a bare topic pre-seeds a multi-source synthesis draft from `d:concordance/<topic>` with compatible `license:` and `![[subwiki/Title]]` transclusions, writing nothing to SQLite unless saved.
- **On-the-fly Concordance views:** `subwikis` merges `d:concordance/<topic>` records across all mounted packs into `/<Topic>` overviews, `/w/<View>/<Topic>` virtual views (supporting `draws: *`, `licenses:`, `languages:`, and `before:`), and the `"Elsewhere"` sidebar — with a zero-extra-read fast path when a topic has `>20` sources.
- **Cold transclusion:** `embed` resolves `![[subwiki/Title]]` against mounted cold packs when not yet in SQLite.
- **Space & bandwidth economy (`NPK2`):** 12-byte index records (-25% index size), solid zstd blocks of 128 entries or about 1 MB of text, whichever comes first, configurable `-level fast|default|better|best`, disk-streamed block assembly during build, `If-None-Match: "0"` → `304 Not Modified` on `?raw`, and `Cache-Control: no-cache` on cold responses, so that an edit shows at once.
- **Blue links across 1B entries:** `Module.Exist` resolves links against the 2-level sorted shard index without decompressing blocks.
- **Low RAM:** Only the 64-byte header, optional zstd dictionary, and coarse 8-byte key index (~24 KB per 1M-entry shard = ~24 MB for 1,024 shards / 1B entries) stay resident.

